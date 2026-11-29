import { describe, expect, it, vi } from "vitest";
import { transcribePDF, type TranscribeCallOptions, type TranscribeDependencies } from "../src/transcribe.js";
import { TranscribeRequestSchema } from "../src/types.js";
import { model } from "./helpers.js";

const SAMPLE_PDF = Buffer.from("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n", "ascii");

function transcribeReq(overrides: Record<string, unknown> = {}) {
  return TranscribeRequestSchema.parse({
    system_prompt: "Transcribe faithfully.",
    user_prompt: "This is page 1 of 1.",
    pdf_base64: SAMPLE_PDF.toString("base64"),
    filename: "slides.pdf",
    model: model(),
    timeout_ms: 5000,
    ...overrides,
  });
}

describe("transcribePDF", () => {
  it("passes PDF file part, usage, and finish_reason without exposing provider errors", async () => {
    let captured: TranscribeCallOptions | undefined;
    const egressClose = vi.fn(async () => undefined);
    const deps: TranscribeDependencies = {
      createEgress: () => ({ fetch: vi.fn(), close: egressClose }),
      createProvider: () => ({
        model: { modelId: "claude-sonnet-4-5" } as never,
        provider: "anthropic",
        providerOptions: { anthropic: { cacheControl: { type: "ephemeral" } } },
      }),
      generateText: async (options) => {
        captured = options;
        return {
          text: "## 第 1 頁\n\nHello",
          finishReason: "stop",
          usage: {
            inputTokens: 120,
            outputTokens: 35,
            inputTokenDetails: { cacheReadTokens: 10, cacheWriteTokens: 5 },
            outputTokenDetails: { reasoningTokens: 4 },
          },
        };
      },
    };

    const out = await transcribePDF(transcribeReq(), undefined, deps);
    expect(out).toEqual({
      status: "ok",
      text: "## 第 1 頁\n\nHello",
      finish_reason: "stop",
      usage: { input: 120, output: 35, reasoning: 4, cache_read: 10, cache_write: 5 },
    });
    expect(egressClose).toHaveBeenCalledOnce();
    expect(captured?.maxOutputTokens).toBe(4000);
    expect(captured?.temperature).toBe(0.3);
    const msg = captured?.messages?.[0];
    expect(msg?.role).toBe("user");
    expect(Array.isArray(msg?.content)).toBe(true);
    const filePart = (msg?.content as unknown[])[1] as { type: string; mediaType: string; filename: string; data: Buffer };
    expect(filePart.type).toBe("file");
    expect(filePart.mediaType).toBe("application/pdf");
    expect(filePart.filename).toBe("slides.pdf");
    expect(Buffer.isBuffer(filePart.data)).toBe(true);
    expect(filePart.data.equals(SAMPLE_PDF)).toBe(true);
  });

  it("preserves finish_reason length, defaults null temperature to 0, and omits temperature with reasoning_effort", async () => {
    let captured: TranscribeCallOptions | undefined;
    const deps: TranscribeDependencies = {
      createEgress: () => ({ fetch: vi.fn(), close: vi.fn(async () => undefined) }),
      createProvider: () => ({ model: { modelId: "m" } as never, provider: "anthropic" }),
      generateText: async (options) => {
        captured = options;
        return { text: "## 第 1 頁\n\ncut", finishReason: "length", usage: { inputTokens: 10, outputTokens: 4000 } };
      },
    };

    const reqDefaultTemp = transcribeReq({ model: model({ temperature: null, reasoning_effort: "" }) });
    await transcribePDF(reqDefaultTemp, undefined, deps);
    expect(captured?.temperature).toBe(0);

    const req = transcribeReq({ model: model({ temperature: null, reasoning_effort: "low" }) });
    const out = await transcribePDF(req, undefined, deps);
    expect(out).toMatchObject({ status: "ok", finish_reason: "length" });
    expect(captured?.temperature).toBeUndefined();
  });

  it("rejects non-PDF payloads before creating egress or calling a model", async () => {
    const createEgress = vi.fn();
    const out = await transcribePDF(
      transcribeReq({ pdf_base64: Buffer.from("not a pdf", "utf8").toString("base64") }),
      undefined,
      {
        createEgress,
        createProvider: vi.fn() as never,
        generateText: vi.fn() as never,
      },
    );
    expect(createEgress).not.toHaveBeenCalled();
    expect(out).toEqual({
      status: "error",
      error: {
        kind: "bad_request",
        retryable: false,
        http_status: null,
        message: "The input file is not a valid PDF.",
      },
    });
  });

  it("redacts upstream provider error details and api keys, and distinguishes timeout from external abort", async () => {
    const deps: TranscribeDependencies = {
      createEgress: () => ({ fetch: vi.fn(), close: vi.fn(async () => undefined) }),
      createProvider: () => ({ model: { modelId: "m" } as never, provider: "openai" }),
      generateText: async () => {
        throw Object.assign(new Error("Upstream rejected secret-provider-key with internal details"), { statusCode: 401 });
      },
    };
    const authErr = await transcribePDF(transcribeReq(), undefined, deps);
    expect(authErr).toEqual({
      status: "error",
      error: {
        kind: "unauthenticated",
        retryable: false,
        http_status: 401,
        message: "The provider or Core credential was refused.",
      },
    });
    expect(JSON.stringify(authErr)).not.toContain("secret-provider-key");

    const timeoutOut = await transcribePDF(transcribeReq({ timeout_ms: 1000 }), undefined, {
      createEgress: () => ({ fetch: vi.fn(), close: vi.fn(async () => undefined) }),
      createProvider: () => ({ model: { modelId: "m" } as never, provider: "openai" }),
      generateText: (options) =>
        new Promise((_resolve, reject) => {
          options.abortSignal?.addEventListener("abort", () => reject(new Error("aborted")), { once: true });
        }),
    });
    expect(timeoutOut).toMatchObject({ status: "error", error: { kind: "timeout", retryable: true } });

    const external = new AbortController();
    external.abort();
    const abortedOut = await transcribePDF(transcribeReq(), external.signal, {
      createEgress: () => ({ fetch: vi.fn(), close: vi.fn(async () => undefined) }),
      createProvider: () => ({ model: { modelId: "m" } as never, provider: "openai" }),
      generateText: (options) =>
        new Promise((_resolve, reject) => {
          if (options.abortSignal?.aborted) reject(new Error("aborted"));
        }),
    });
    expect(abortedOut).toMatchObject({ status: "error", error: { kind: "aborted", retryable: false } });
  });
});
