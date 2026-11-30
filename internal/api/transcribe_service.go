package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/config"
	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/pricing"
	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/provider"
	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/registry"
	runtimeRunner "github.com/AIShie-Education/AIShie-Agent-Runtime/internal/runner"
	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/store"
	"github.com/AIShie-Education/AIShie-Agent-Runtime/internal/webauth"
)

type serviceTranscribeResponse struct {
	Text         string         `json:"text"`
	FinishReason string         `json:"finish_reason"`
	Usage        provider.Usage `json:"usage"`
	CostPUSD     int64          `json:"cost_pusd"`
	Priced       bool           `json:"priced"`
	PriceVersion string         `json:"price_version,omitempty"`
}

func (s *Server) activePriceTable(ctx context.Context) *pricing.Table {
	file := s.prices()
	if s.o.Store == nil {
		return file
	}
	pctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	stored, changed, err := s.o.Store.SitePrices(pctx)
	if err != nil {
		s.o.Log.Warn("services/core/transcribe: site prices unavailable")
		return file
	}
	if len(stored) == 0 {
		return file
	}
	rows := make([]pricing.Row, len(stored))
	for i, p := range stored {
		rows[i] = registry.PriceRow(p)
	}
	return file.WithSite(pricing.SiteVersion(changed), rows)
}

// TranscribeRunner is the narrow face of the loopback TypeScript runner used
// for Core-initiated PDF transcription.
type TranscribeRunner interface {
	Transcribe(context.Context, runtimeRunner.TranscribeRequest) (*runtimeRunner.TranscribeResult, error)
}

const (
	maxTranscribeBodyBytes = 72 << 20
	transcribeReadTimeout  = 2 * time.Minute
	transcribeWriteTimeout = 6 * time.Minute
)

func (s *Server) coreService(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.o.Verifier == nil {
			WriteError(w, Error{Code: CodeUnavailable, Reason: ReasonKeysUnavailable,
				Message: "the runtime cannot check assertions now"})
			return
		}
		token, sent, bad := bearer(r)
		var err error = &webauth.Error{Reason: webauth.ReasonMalformed}
		if !bad {
			err = s.o.Verifier.VerifyService(r.Context(), token, webauth.ServiceCore)
		}
		if err != nil {
			s.refused(w, r, err, sent)
			return
		}
		if rec, ok := w.(*recorder); ok {
			rec.actor = webauth.ServiceCore
		}
		h(w, r)
	})
}

type serviceTranscribeProbeRequest struct {
	Model runtimeRunner.Model `json:"model"`
}

func (s *Server) serviceTranscribeProbe(w http.ResponseWriter, r *http.Request) {
	var req serviceTranscribeProbeRequest
	if !readBody(w, r, &req) {
		return
	}
	if err := validateRunnerModel(&req.Model, "/model"); err != nil {
		WriteError(w, *err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), runtimeRunner.ProbeTimeout+5*time.Second)
	defer cancel()
	tr := runtimeRunner.ProbeResult{Result: runtimeRunner.ResultUnreachable}
	if s.o.Runner != nil {
		got, err := s.o.Runner.Probe(ctx, req.Model)
		if err != nil {
			s.o.Log.Warn("services/core/transcribe/probe: runner probe response invalid", "provider", req.Model.Provider, "adapter", req.Model.Adapter)
		} else {
			tr = got
		}
	}
	writeJSON(w, http.StatusOK, KeyTest{Result: tr.Result, HTTPStatus: tr.HTTPStatus, ProviderCode: tr.ProviderCode, LatencyMS: tr.LatencyMS})
}

func (s *Server) serviceTranscribe(w http.ResponseWriter, r *http.Request) {
	if !noQuery(w, r) {
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(s.o.Now().Add(transcribeReadTimeout))
	_ = rc.SetWriteDeadline(s.o.Now().Add(transcribeWriteTimeout))

	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxTranscribeBodyBytes))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		WriteError(w, Error{Code: CodeInvalidArgument, Reason: ReasonBodyTooLarge, Message: "the request body is too large"})
		return
	case err != nil:
		WriteError(w, Error{Code: CodeInvalidArgument, Reason: ReasonMalformedJSON, Message: "the request body could not be read"})
		return
	case len(bytes.TrimSpace(raw)) == 0:
		WriteError(w, Error{Code: CodeInvalidArgument, Reason: ReasonMissingField, Message: "the request needs a body: one JSON object",
			Details: map[string]any{"field": ""}})
		return
	case !isJSON(r.Header.Get("Content-Type")):
		WriteError(w, Error{Code: CodeInvalidArgument, Reason: ReasonNotJSON,
			Message: "a request's body must be JSON (Content-Type: application/json)"})
		return
	}

	var req runtimeRunner.TranscribeRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		if name, ok := unknownField(err); ok {
			WriteError(w, *fieldError(CodeInvalidArgument, ReasonUnknownField, "/"+pointerEscape(name), "the body has a member this route does not take"))
			return
		}
		WriteError(w, Error{Code: CodeInvalidArgument, Reason: ReasonMalformedJSON, Message: "the body is not JSON of this route's shape"})
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		WriteError(w, Error{Code: CodeInvalidArgument, Reason: ReasonMalformedJSON, Message: "something follows the body's object"})
		return
	}

	if err := validateTranscribeRequest(&req); err != nil {
		WriteError(w, *err)
		return
	}

	tr, ok := s.o.Runner.(TranscribeRunner)
	if s.o.Runner == nil || !ok {
		WriteError(w, Error{Code: CodeUnavailable, Reason: ReasonRunnerUnavailable, Message: "the transcription runner is not available"})
		return
	}

	started := s.o.Now()
	timeout := time.Duration(req.TimeoutMS) * time.Millisecond
	ctx, cancel := context.WithTimeout(r.Context(), timeout+10*time.Second)
	defer cancel()

	res, err := tr.Transcribe(ctx, req)
	if err != nil {
		var re *runtimeRunner.Error
		if errors.As(err, &re) {
			code := CodeUnavailable
			switch {
			case re.Kind == "bad_request":
				code = CodeInvalidArgument
			case !re.Retryable:
				code = CodeFailedPrecondition
			}
			WriteError(w, Error{
				Code:    code,
				Reason:  ReasonTranscribeFailed,
				Message: re.Message,
				Details: map[string]any{"kind": re.Kind, "retryable": re.Retryable},
			})
			return
		}
		if r.Context().Err() != nil {
			return
		}
		WriteError(w, Error{
			Code:    CodeUnavailable,
			Reason:  ReasonTranscribeFailed,
			Message: "the transcription call could not be completed",
			Details: map[string]any{"kind": "provider_failed", "retryable": true},
		})
		return
	}

	finished := s.o.Now()
	prov := strings.TrimSpace(req.Model.Provider)
	if prov == "" {
		var baseURL string
		if req.Model.BaseURL != nil {
			baseURL = *req.Model.BaseURL
		}
		prov = provider.DetectProvider(req.Model.Adapter, baseURL)
	}
	price, priced := s.lookup(s.activePriceTable(r.Context()), prov, req.Model.ModelID, finished)
	var costPUSD int64
	var priceVersion string
	if priced {
		priceVersion = price.Version
		costPUSD = price.Cost(res.Usage)
	}
	if s.o.Store != nil {
		lctx, lcancel := context.WithTimeout(context.WithoutCancel(r.Context()), storeTimeout)
		call := store.LLMCall{
			ID:           uuid.NewString(),
			Kind:         store.CallTranscription,
			At:           finished,
			Adapter:      req.Model.Adapter,
			Provider:     prov,
			Model:        req.Model.ModelID,
			Stop:         res.FinishReason,
			RawStop:      res.FinishReason,
			Input:        res.Usage.Input,
			CacheRead:    res.Usage.CacheRead,
			CacheWrite:   res.Usage.CacheWrite,
			Output:       res.Usage.Output,
			Reasoning:    res.Usage.Reasoning,
			Estimated:    res.Usage.Estimated,
			RawUsage:     runtimeRunner.RawUsage(res.Usage),
			PriceVersion: priceVersion,
			CostPUSD:     costPUSD,
			KeySource:    config.KeySchool,
			LatencyMS:    max(finished.Sub(started).Milliseconds(), 0),
		}
		if recErr := s.o.Store.RecordLLMCall(lctx, call); recErr != nil {
			s.o.Log.Warn("services/core/transcribe: failed to record llm call",
				"provider", prov, "model", req.Model.ModelID)
		}
		lcancel()
	}

	writeJSON(w, http.StatusOK, serviceTranscribeResponse{
		Text:         res.Text,
		FinishReason: res.FinishReason,
		Usage:        res.Usage,
		CostPUSD:     costPUSD,
		Priced:       priced,
		PriceVersion: priceVersion,
	})
}

func validateRunnerModel(m *runtimeRunner.Model, at string) *Error {
	if strings.TrimSpace(m.Adapter) == "" {
		return fieldError(CodeInvalidArgument, ReasonMissingField, at+"/adapter", "adapter is required")
	}
	if strings.TrimSpace(m.ModelID) == "" {
		return fieldError(CodeInvalidArgument, ReasonMissingField, at+"/model_id", "model_id is required")
	}
	if m.Headers == nil {
		m.Headers = map[string]string{}
	}
	if m.MaxOutputTokens <= 0 {
		m.MaxOutputTokens = 8192
	}
	return nil
}

func validateTranscribeRequest(req *runtimeRunner.TranscribeRequest) *Error {
	switch {
	case strings.TrimSpace(req.SystemPrompt) == "":
		return fieldError(CodeInvalidArgument, ReasonMissingField, "/system_prompt", "system_prompt is required")
	case strings.TrimSpace(req.UserPrompt) == "":
		return fieldError(CodeInvalidArgument, ReasonMissingField, "/user_prompt", "user_prompt is required")
	case strings.TrimSpace(req.PDFBase64) == "":
		return fieldError(CodeInvalidArgument, ReasonMissingField, "/pdf_base64", "pdf_base64 is required")
	}
	if err := validateRunnerModel(&req.Model, "/model"); err != nil {
		return err
	}
	if strings.TrimSpace(req.Filename) == "" {
		req.Filename = "document.pdf"
	}
	if req.TimeoutMS <= 0 {
		req.TimeoutMS = 300_000
	} else if req.TimeoutMS > 600_000 {
		return fieldError(CodeInvalidArgument, ReasonInvalidField, "/timeout_ms", "timeout_ms must be at most 600000")
	}
	return nil
}
