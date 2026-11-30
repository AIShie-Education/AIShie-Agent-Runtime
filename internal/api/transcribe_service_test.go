package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/provider"
	runtimeRunner "github.com/AIShie-Education/AIShie-Agent-Runtime/internal/runner"
	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/webauth"
)

type fakeTranscribeRunner struct {
	probeRes runtimeRunner.ProbeResult
	probeErr error
	gotModel runtimeRunner.Model
	transRes *runtimeRunner.TranscribeResult
	transErr error
	gotTrans runtimeRunner.TranscribeRequest
}

func (f *fakeTranscribeRunner) Probe(_ context.Context, m runtimeRunner.Model) (runtimeRunner.ProbeResult, error) {
	f.gotModel = m
	return f.probeRes, f.probeErr
}

func (f *fakeTranscribeRunner) Transcribe(_ context.Context, req runtimeRunner.TranscribeRequest) (*runtimeRunner.TranscribeResult, error) {
	f.gotTrans = req
	return f.transRes, f.transErr
}

func (c minter) serviceAssertion(t *testing.T, sub string) string {
	t.Helper()
	return c.assert(t, map[string]any{
		"iss": issuer, "aud": audience, "sub": sub,
		"iat": at.Unix(), "nbf": at.Unix(), "exp": at.Add(2 * time.Minute).Unix(),
		"jti": "svc-jti-1", "kind": "service",
	})
}

func doInMemory(t *testing.T, s *Server, method, path, bearer string, body any) answer {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return answer{code: rec.Code, header: rec.Header(), body: rec.Body.String()}
}

func TestCoreTranscribeServiceAuthAndRoutes(t *testing.T) {
	runner := &fakeTranscribeRunner{
		probeRes: runtimeRunner.ProbeResult{Result: runtimeRunner.ResultOK, LatencyMS: 42},
		transRes: &runtimeRunner.TranscribeResult{
			Text: "## 第 1 頁\n\nContent", FinishReason: "stop",
			Usage: provider.Usage{Input: 100, Output: 25},
		},
	}
	f := newFixture(t, func(o *Options) { o.Runner = runner })
	svcTok := f.core.serviceAssertion(t, webauth.ServiceCore)
	humanTok := f.core.assert(t, claims(yuki, "root", nil))

	modelPayload := map[string]any{
		"adapter": "gemini", "provider": "gemini", "model_id": "gemini-2.5-flash", "api_key": "gk-secret", "hosted": true,
	}

	// Rejects missing auth, human assertions, and wrong service subject.
	if got := doInMemory(t, f.s, http.MethodPost, Prefix+"services/core/transcribe/probe", "", map[string]any{"model": modelPayload}); got.code != http.StatusUnauthorized {
		t.Fatalf("missing auth = %d %s", got.code, got.body)
	}
	if got := doInMemory(t, f.s, http.MethodPost, Prefix+"services/core/transcribe/probe", humanTok, map[string]any{"model": modelPayload}); got.code != http.StatusUnauthorized {
		t.Fatalf("human auth = %d %s", got.code, got.body)
	}
	if got := doInMemory(t, f.s, http.MethodPost, Prefix+"services/core/transcribe", f.core.serviceAssertion(t, "service:other"), map[string]any{}); got.code != http.StatusUnauthorized {
		t.Fatalf("wrong sub = %d %s", got.code, got.body)
	}

	// Probe works with service:core assertion.
	probeAns := doInMemory(t, f.s, http.MethodPost, Prefix+"services/core/transcribe/probe", svcTok, map[string]any{"model": modelPayload})
	if probeAns.code != http.StatusOK {
		t.Fatalf("probe = %d %s", probeAns.code, probeAns.body)
	}
	var kt KeyTest
	probeAns.decode(t, &kt)
	if kt.Result != "ok" || kt.LatencyMS != 42 || runner.gotModel.APIKey != "gk-secret" {
		t.Fatalf("probe out = %+v, model = %+v", kt, runner.gotModel)
	}

	// Transcribe works and forwards fields + defaults cleanly.
	trAns := doInMemory(t, f.s, http.MethodPost, Prefix+"services/core/transcribe", svcTok, map[string]any{
		"system_prompt": "sys", "user_prompt": "user", "pdf_base64": "JVBERi0xLjQK", "model": modelPayload,
	})
	if trAns.code != http.StatusOK {
		t.Fatalf("transcribe = %d %s", trAns.code, trAns.body)
	}
	var trOut runtimeRunner.TranscribeResult
	trAns.decode(t, &trOut)
	if trOut.Text != "## 第 1 頁\n\nContent" || trOut.Usage.Input != 100 || runner.gotTrans.Filename != "document.pdf" {
		t.Fatalf("transcribe out = %+v, req = %+v", trOut, runner.gotTrans)
	}

	// Maps runner error cleanly without leaking secrets.
	runner.transErr = &runtimeRunner.Error{Kind: "context_overflow", Retryable: false, HTTPStatus: 400, Message: "too large"}
	errAns := doInMemory(t, f.s, http.MethodPost, Prefix+"services/core/transcribe", svcTok, map[string]any{
		"system_prompt": "sys", "user_prompt": "user", "pdf_base64": "JVBERi0xLjQK", "model": modelPayload,
	})
	if errAns.code != http.StatusUnprocessableEntity {
		t.Fatalf("runner err = %d %s", errAns.code, errAns.body)
	}
	var env errorBody
	errAns.decode(t, &env)
	if env.Error.Details["reason"] != ReasonTranscribeFailed || env.Error.Details["kind"] != "context_overflow" || env.Error.Details["retryable"] != false {
		t.Fatalf("error envelope = %+v", env)
	}
}

func TestCoreTranscribeServicePricingAndCostLedger(t *testing.T) {
	runner := &fakeTranscribeRunner{
		transRes: &runtimeRunner.TranscribeResult{
			Text:         "## 第 1 頁\n\nContent",
			FinishReason: "stop",
			Usage:        provider.Usage{Input: 1_000_000, Output: 100_000},
		},
	}
	f := newFixture(t, func(o *Options) { o.Runner = runner })
	svcTok := f.core.serviceAssertion(t, webauth.ServiceCore)
	humanTok := f.core.assert(t, claims(yuki, "root", nil))

	priceAns := doInMemory(t, f.s, http.MethodPost, Prefix+"admin/prices", humanTok, map[string]any{
		"id":           "gemini-flash",
		"provider":     "gemini",
		"model":        "gemini-2.5-flash",
		"from":         "2026-01-01",
		"usd_per_mtok": map[string]any{"input": "0.30", "output": "2.50"},
	})
	if priceAns.code != http.StatusCreated && priceAns.code != http.StatusOK {
		t.Fatalf("create price = %d %s", priceAns.code, priceAns.body)
	}

	// Priced transcription call records cost_pusd and site price version.
	trAns := doInMemory(t, f.s, http.MethodPost, Prefix+"services/core/transcribe", svcTok, map[string]any{
		"system_prompt": "sys",
		"user_prompt":   "user",
		"pdf_base64":    "JVBERi0xLjQK",
		"model": map[string]any{
			"adapter":  "gemini",
			"provider": "gemini",
			"model_id": "gemini-2.5-flash",
			"api_key":  "gk-secret",
			"hosted":   true,
		},
	})
	if trAns.code != http.StatusOK {
		t.Fatalf("priced transcribe = %d %s", trAns.code, trAns.body)
	}
	var pricedResp serviceTranscribeResponse
	trAns.decode(t, &pricedResp)
	if !pricedResp.Priced || pricedResp.CostPUSD != 550_000_000_000 || !strings.HasSuffix(pricedResp.PriceVersion, "/gemini-flash") {
		t.Fatalf("unexpected priced response: %+v", pricedResp)
	}

	// Unpriced transcription call returns priced=false, cost_pusd=0, and records an unpriced transcription call.
	unpricedAns := doInMemory(t, f.s, http.MethodPost, Prefix+"services/core/transcribe", svcTok, map[string]any{
		"system_prompt": "sys",
		"user_prompt":   "user",
		"pdf_base64":    "JVBERi0xLjQK",
		"model": map[string]any{
			"adapter":  "gemini",
			"provider": "gemini",
			"model_id": "unknown-model",
			"api_key":  "gk-secret",
			"hosted":   true,
		},
	})
	if unpricedAns.code != http.StatusOK {
		t.Fatalf("unpriced transcribe = %d %s", unpricedAns.code, unpricedAns.body)
	}
	var unpricedResp serviceTranscribeResponse
	unpricedAns.decode(t, &unpricedResp)
	if unpricedResp.Priced || unpricedResp.CostPUSD != 0 || unpricedResp.PriceVersion != "" {
		t.Fatalf("unexpected unpriced response: %+v", unpricedResp)
	}

	// Admin costs report summarizes both transcription calls under kind=transcription.
	costsAns := doInMemory(t, f.s, http.MethodGet, Prefix+"admin/costs?since=2026-09-28&until=2026-09-28&group=agent", humanTok, nil)
	if costsAns.code != http.StatusOK {
		t.Fatalf("costs = %d %s", costsAns.code, costsAns.body)
	}
	var report CostReport
	costsAns.decode(t, &report)
	if report.Total.CostUSD != "0.550000" || len(report.Total.Lines) != 1 ||
		report.Total.Lines[0].Kind != CostKindTranscription || report.Total.Lines[0].Calls != 2 ||
		report.Total.Lines[0].UnpricedCalls != 1 || report.Total.Lines[0].CostUSD != "0.550000" {
		t.Fatalf("unexpected cost report: %+v", report)
	}
}
