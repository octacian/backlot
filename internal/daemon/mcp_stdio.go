package daemon

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// stdioBackend is called with router.mu held. The scene admission fence and
// mcpMu prevent a lazy activation from racing teardown's journal/owner snapshot.
func (r *mcpRouter) stdioBackend(ctx context.Context, d mcpDestination) (*mcpBackend, error) {
	entry := d.entry
	entry.mcpMu.Lock()
	defer entry.mcpMu.Unlock()
	r.service.mu.Lock()
	active := !r.service.closing && !entry.taskAdmissionClosed && r.service.executions[d.instance.ID] == entry
	r.service.mu.Unlock()
	if !active {
		return nil, problem("mcp_stale", "MCP scene admission closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snapshot, err := r.service.store.snapshot(d.instance.ID)
	if err != nil {
		return nil, err
	}
	journal, err := r.service.store.runtime(d.instance.ID)
	if err != nil {
		return nil, err
	}
	input, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	reader, output, err := os.Pipe()
	if err != nil {
		_ = input.Close()
		_ = writer.Close()
		return nil, err
	}
	closePipes := sync.OnceFunc(func() { _ = writer.Close(); _ = reader.Close() })
	backendCtx, cancel := context.WithCancel(r.ctx)
	stopPipes := context.AfterFunc(backendCtx, closePipes)
	b := &mcpBackend{ctx: backendCtx, cancel: cancel, instance: d.instance.ID, attempt: entry.attempt}
	r.service.mu.Lock()
	active = !r.service.closing && !entry.taskAdmissionClosed && r.service.executions[d.instance.ID] == entry
	if active {
		if entry.mcpCancel == nil {
			entry.mcpCancel = map[*mcpBackend]context.CancelFunc{}
		}
		entry.mcpCancel[b] = cancel
	}
	r.service.mu.Unlock()
	connected := false
	defer func() {
		if !connected {
			cancel()
			closePipes()
			stopPipes()
			r.service.mu.Lock()
			delete(entry.mcpCancel, b)
			r.service.mu.Unlock()
		}
	}()
	if !active {
		_ = input.Close()
		_ = output.Close()
		return nil, problem("mcp_stale", "MCP scene admission closed")
	}
	activationCtx, release := mcpOperationContext(ctx, backendCtx)
	defer release()
	c := d.component
	group, err := r.service.launch(activationCtx, d.instance.ID, c.Name, c.Executable, *c.Command, c.WorkingDirectory, c.Environment, snapshot, d.instance.Execution, entry, &journal, input, output)
	_ = input.Close()
	_ = output.Close()
	if err != nil {
		cancel()
		closePipes()
		stopPipes()
		if group != nil {
			err = errors.Join(err, group.Stop(entry.grace))
		}
		return nil, err
	}
	closeProtocol := sync.OnceFunc(func() {
		cancel()
		closePipes()
		stopPipes()
		// Failure remains on Group and in the durable journal for ordinary scene
		// cleanup/recovery; disconnect cannot waive the parent's resource fence.
		_ = group.Stop(entry.grace)
	})
	client := mcp.NewClient(&mcp.Implementation{Name: "backlot", Version: "1"}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}})
	connectCtx, finish := context.WithTimeout(ctx, 30*time.Second)
	stopConnect := context.AfterFunc(connectCtx, cancel)
	session, err := client.Connect(backendCtx, &mcp.IOTransport{Reader: reader, Writer: writer}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	stopConnect()
	finish()
	if err != nil {
		cancel()
		closePipes()
		stopPipes()
		_ = group.Stop(entry.grace)
		return nil, problem("mcp_unavailable", "supervised MCP stdio connection failed")
	}
	b.session = session
	b.closeProtocol = closeProtocol
	r.service.mu.Lock()
	active = !r.service.closing && !entry.taskAdmissionClosed && r.service.executions[d.instance.ID] == entry
	if active {
		if entry.mcpCancel == nil {
			entry.mcpCancel = map[*mcpBackend]context.CancelFunc{}
		}
		entry.mcpCancel[b] = cancel
	}
	r.service.mu.Unlock()
	if !active {
		cancel()
		closePipes()
		stopPipes()
		_ = session.Close()
		_ = group.Stop(entry.grace)
		return nil, problem("mcp_stale", "MCP scene stopped during connection")
	}
	connected = true
	r.backends[d.id] = b
	return b, nil
}
