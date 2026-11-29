import { generateText } from "ai";
import { classifyError, RunnerError, statusOf } from "./errors.js";
import { createEgress, type Egress, type EgressOptions } from "./net.js";
import { createProvider, type ProviderBundle } from "./providers.js";
import { detectOpenRouter, usageOf, type StreamUsage } from "./run.js";
import type { ModelConfig, TranscribeRequest, TranscribeResponse } from "./types.js";

export type TranscribeCallOptions = Parameters<typeof generateText>[0];

export interface TranscribeCallResult {
  text: string;
  finishReason?: unknown;
  usage?: StreamUsage;
}

export interface TranscribeDependencies {
  createEgress: (options: EgressOptions) => Egress;
  createProvider: (config: ModelConfig, fetchImpl: typeof globalThis.fetch) => ProviderBundle;
  generateText: (options: TranscribeCallOptions) => Promise<TranscribeCallResult>;
}

export const defaultTranscribeDependencies: TranscribeDependencies = {
  createEgress,
  createProvider,
  generateText: (options) => generateText(options),
};

const PDF_MAGIC = Buffer.from("%PDF-", "ascii");

function decodePDF(base64: string): Buffer {
  const pdf = Buffer.from(base64, "base64");
  if (pdf.length < PDF_MAGIC.length || !pdf.subarray(0, PDF_MAGIC.length).equals(PDF_MAGIC)) {
    throw new RunnerError("bad_request", "The input file is not a valid PDF.");
  }
  return pdf;
}

/**
 * Transcribes a PDF slice via a single stateless model call with no MCP connection
 * or conversation state. Provider errors are classified into fixed, secret-free sentences.
 */
export async function transcribePDF(
  request: TranscribeRequest,
  externalSignal?: AbortSignal,
  dependencies: TranscribeDependencies = defaultTranscribeDependencies,
): Promise<TranscribeResponse> {
  const controller = new AbortController();
  let timedOut = false;
  const onExternalAbort = () => {
    if (!controller.signal.aborted) controller.abort();
  };
  if (externalSignal?.aborted) onExternalAbort();
  externalSignal?.addEventListener("abort", onExternalAbort, { once: true });
  const timer = setTimeout(() => {
    timedOut = true;
    if (!controller.signal.aborted) controller.abort();
  }, request.timeout_ms);

  let egress: Egress | undefined;
  try {
    const pdfBuffer = decodePDF(request.pdf_base64);
    egress = dependencies.createEgress({
      hosted: request.model.hosted,
      baseURL: request.model.base_url,
      openrouter: request.model.provider === "openrouter" || detectOpenRouter(request.model) ? request.model.openrouter : null,
    });
    const provider = dependencies.createProvider(request.model, egress.fetch);
    const temperature = request.model.temperature ?? (request.model.reasoning_effort ? undefined : 0);
    const result = await dependencies.generateText({
      model: provider.model,
      system: request.system_prompt,
      messages: [
        {
          role: "user",
          content: [
            { type: "text", text: request.user_prompt },
            { type: "file", data: pdfBuffer, mediaType: "application/pdf", filename: request.filename },
          ],
        },
      ],
      maxOutputTokens: request.model.max_output_tokens,
      ...(temperature === undefined ? {} : { temperature }),
      ...(request.model.top_p === null ? {} : { topP: request.model.top_p }),
      maxRetries: 0,
      abortSignal: controller.signal,
      providerOptions: provider.providerOptions,
      onWarning: () => { /* Provider warnings can contain request details; never log them. */ },
    });
    const finishReason = String(result.finishReason ?? "stop");
    if (/content.?filter/i.test(finishReason)) {
      throw new RunnerError("content_filter", "The model refused this content.");
    }
    return {
      status: "ok",
      text: result.text,
      finish_reason: finishReason,
      usage: usageOf(result.usage ?? {}),
    };
  } catch (error) {
    const classified = classifyError(error, {
      aborted: Boolean(externalSignal?.aborted),
      timedOut,
    });
    return {
      status: "error",
      error: {
        kind: classified.kind,
        retryable: classified.retryable,
        http_status: statusOf(error),
        message: classified.message,
      },
    };
  } finally {
    clearTimeout(timer);
    externalSignal?.removeEventListener("abort", onExternalAbort);
    if (egress) await egress.close().catch(() => undefined);
  }
}
