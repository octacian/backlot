package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	v1 "github.com/octacian/backlot/api/v1"
)

type mcpStream struct {
	io.ReadCloser
	reader *io.PipeReader
	writer *io.PipeWriter
	cancel context.CancelFunc
}

func (s *mcpStream) Write(p []byte) (int, error) { return s.writer.Write(p) }

// Close releases both directions and cancels the owned exchange.
func (s *mcpStream) Close() error {
	s.cancel()
	return errors.Join(s.writer.Close(), s.reader.Close(), s.ReadCloser.Close())
}

// ConnectMCP opens one caller-owned duplex MCP stream after a validated binding.
// Closing it releases backend sessions, never the scenes. It never retries.
func (c *Client) ConnectMCP(ctx context.Context, binding v1.MCPBinding) (io.ReadWriteCloser, error) {
	if err := binding.Validate(); err != nil {
		return nil, err
	}
	prelude, err := json.Marshal(binding)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	// HTTP wraps the MultiReader in a no-op closer. Keep blocked protocol writes
	// cancellable independently of the SDK's detached connection contexts.
	pipesClosed := make(chan struct{})
	context.AfterFunc(ctx, func() { _ = reader.CloseWithError(ctx.Err()); _ = writer.CloseWithError(ctx.Err()); close(pipesClosed) })
	cancelPipes := func() { cancel(); <-pipesClosed }
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://backlot/v1/mcp/connect", io.MultiReader(bytes.NewReader(append(prelude, '\n')), reader))
	if err != nil {
		cancelPipes()
		_ = reader.Close()
		_ = writer.Close()
		return nil, err
	}
	req.Header.Set("X-Backlot-API-Version", v1.Version)
	req.Header.Set("Content-Type", "application/x-ndjson")
	hc := *c.http
	hc.Timeout = 0
	res, err := hc.Do(req)
	if err != nil {
		cancelPipes()
		_ = reader.Close()
		_ = writer.Close()
		return nil, &v1.PlanError{Code: "daemon_unavailable", Message: "MCP stream connection failed; no automatic retry"}
	}
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/x-ndjson" || res.Header.Get("X-Backlot-API-Version") != v1.Version {
		defer cancelPipes()
		defer func() { _ = res.Body.Close() }()
		defer func() { _ = reader.Close() }()
		defer func() { _ = writer.Close() }()
		var envelope v1.ErrorResponse
		if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&envelope) == nil && envelope.Error.Code != "" {
			return nil, &envelope.Error
		}
		return nil, &v1.PlanError{Code: "invalid_response", Message: "MCP stream binding was rejected or incompatible"}
	}
	return &mcpStream{ReadCloser: res.Body, reader: reader, writer: writer, cancel: cancelPipes}, nil
}
