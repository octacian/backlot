package client

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
)

func TestMCPContextInterruptsBlockedWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var requestBody io.ReadCloser
	cli := New("unused")
	defer cli.Close()
	cli.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestBody = req.Body
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/x-ndjson"}, "X-Backlot-Api-Version": []string{v1.Version}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	stream, err := cli.ConnectMCP(ctx, v1.MCPBinding{APIVersion: v1.Version, CWD: "/fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	done := make(chan error, 1)
	go func() { _, err := io.WriteString(stream, strings.Repeat("x", 64<<10)); done <- err }()
	reader := bufio.NewReader(requestBody)
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	// Receiving only the first byte leaves the larger pipe write pending.
	if _, err := reader.ReadByte(); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled pending write succeeded")
		}
	case <-time.After(15 * time.Second):
		_ = stream.Close()
		<-done
		t.Fatal("cancel did not interrupt pending write")
	}
}
