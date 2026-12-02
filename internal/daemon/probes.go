package daemon

import (
	"context"
	"errors"
	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/native"
	"github.com/octacian/backlot/internal/plan"
	"github.com/octacian/backlot/internal/tlsverify"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (s *service) awaitProbe(ctx context.Context, id string, c v1.PlannedComponent, snapshot plan.Snapshot, result *v1.ExecutionResult, entry *execution, journal *runtimeRecord, group workload, services map[string]workload) error {
	timeout, err := parseDuration(c.Readiness.Timeout, 0)
	if err != nil {
		return err
	}
	probeCtx, cancel := withDeadline(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := serviceFailure(services); err != nil {
			for _, port := range c.Ports {
				if c.Runtime == v1.Container {
					continue
				}
				conflict, checkErr := group.(*native.Group).ListenerConflict(probeCtx, result.Ports[port.Resource])
				if checkErr != nil {
					return checkErr
				}
				if conflict {
					return problem("port_conflict", "unrelated listener occupied allocated port")
				}
			}
			return err
		}
		var ready bool
		if c.Readiness.Kind == "command" {
			command := *c.Readiness.Command
			if command.WorkingDirectory == "" && c.Command != nil {
				command.WorkingDirectory = c.Command.WorkingDirectory
			}
			probe, err := s.launch(probeCtx, id, c.Name, c.Readiness.Executable, command, c.Readiness.WorkingDirectory, c.Environment, snapshot, result, entry, journal)
			if err != nil {
				return err
			}
			exit, waitErr := waitJob(probeCtx, probe, services)
			cleanupErr := probe.Stop(0)
			if cleanupErr != nil {
				return cleanupErr
			}
			if waitErr == nil && exit != nil && exit.Known && exit.Code == 0 && exit.Error == "" {
				ready = true
			}
		} else {
			value := *c.Readiness.Target
			sensitive := value.Redacted
			if value.Redacted {
				value = snapshot.Secrets[c.Name+"/readiness"]
			}
			target, err := resolvedValue(value, c.Name+"/readiness", id, snapshot, result, entry, v1.Native)
			if err != nil {
				return err
			}
			if err := validateProbeDestination(c.Readiness.Kind, target); err != nil {
				return err
			}
			if c.Runtime == v1.Container {
				if err := containerProbeOwned(probeCtx, entry.docker, group.(*dockerWork), c, result.Ports, publishAddress(snapshot.Docker), probeAddress(c.Readiness.Kind, target, mappedAddress(snapshot.Docker))); err != nil {
					return err
				}
				address := mappedAddress(snapshot.Docker)
				pinned := probeAddress(c.Readiness.Kind, target, address)
				ready, err = probeDestination(probeCtx, c.Readiness.Kind, target, pinned)
			} else {
				listener := s.listenerObservation
				if listener == nil {
					listener = group.(*native.Group).ListenerEndpoint
				}
				ready, err = networkProbeWith(probeCtx, c.Readiness.Kind, target, listener)
			}
			var typed *v1.PlanError
			if errors.As(err, &typed) && typed.Code == "port_conflict" && !probeUsesAllocation(value, c, result.Ports, c.Readiness.Kind, target) {
				return problem("readiness_unowned", "literal probe target has an unrelated listener; owned runtime stopped without retry")
			}
			if err != nil {
				if sensitive {
					if errors.Is(err, context.Canceled) {
						return context.Canceled
					}
					if errors.Is(err, context.DeadlineExceeded) {
						return context.DeadlineExceeded
					}
					var detail *v1.PlanError
					if errors.As(err, &detail) {
						return problem(detail.Code, "sensitive readiness check failed")
					}
					return problem("readiness_failed", "sensitive readiness check failed")
				}
				return err
			}
		}
		if ready {
			return serviceFailure(services)
		}
		select {
		case <-probeCtx.Done():
			return probeCtx.Err()
		case <-ticker.C:
		}
	}
}
func networkProbe(ctx context.Context, kind, target string, pgid int) (bool, error) {
	return networkProbeWith(ctx, kind, target, func(ctx context.Context, address string) (bool, bool, error) {
		if pgid == 0 {
			return true, false, nil
		}
		return native.ListenerEndpoint(ctx, pgid, address)
	})
}

func networkProbeWith(ctx context.Context, kind, target string, listener func(context.Context, string) (bool, bool, error)) (bool, error) {
	address := target
	if kind == "http" {
		u, err := url.Parse(target)
		if err != nil {
			return false, err
		}
		port := u.Port()
		if port == "" {
			port = "80"
			if u.Scheme == "https" {
				port = "443"
			}
		}
		address = net.JoinHostPort(u.Hostname(), port)
	} else if !strings.Contains(address, ":") {
		address = net.JoinHostPort("127.0.0.1", address)
	}
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return false, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return false, errors.New("invalid probe port")
	}
	resolveCtx, resolveCancel := context.WithTimeout(ctx, time.Second)
	addresses, err := localProbeAddresses(resolveCtx, host, net.DefaultResolver.LookupNetIP)
	resolveCancel()
	if err != nil {
		return false, err
	}
	pinned := ""
	conflict := false
	for _, ip := range addresses {
		endpoint := net.JoinHostPort(ip.String(), portText)
		owned, unrelated, err := listener(ctx, endpoint)
		if err != nil {
			// An unavailable observation never authorizes a dial; the readiness
			// owner retries within its existing cancellation/deadline budget.
			if errors.Is(err, native.ErrListenerObservationUnavailable) {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				return false, nil
			}
			return false, err
		}
		if owned {
			pinned = endpoint
			break
		}
		conflict = conflict || unrelated
	}
	if pinned == "" {
		if conflict {
			return false, problem("port_conflict", "unrelated destination listener cannot satisfy readiness")
		}
		return false, nil
	}
	return probeDestination(ctx, kind, target, pinned)
}

func probeDestination(ctx context.Context, kind, target, pinned string) (bool, error) {
	attempt, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if kind == "tcp" {
		conn, err := (&net.Dialer{}).DialContext(attempt, "tcp", pinned)
		if err != nil {
			return false, nil
		}
		return true, conn.Close()
	}
	request, err := http.NewRequestWithContext(attempt, http.MethodGet, target, nil)
	if err != nil {
		return false, err
	}
	if request.URL.Scheme == "https" {
		verified, err := tlsverify.Run(attempt, tlsverify.Request{URL: target, Pinned: pinned}, false)
		if err != nil {
			return false, nil
		}
		return verified.Verified && verified.StatusCode >= 200 && verified.StatusCode < 400, nil
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, pinned)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return false, nil
	}
	closeErr := response.Body.Close()
	return response.StatusCode >= 200 && response.StatusCode < 400, closeErr
}

// Resolve once, validate every result, then dial only the chosen numeric endpoint.
// Hostname rebinding or remote listeners cannot substitute for local ownership.
func localProbeAddresses(ctx context.Context, host string, lookup func(context.Context, string, string) ([]netip.Addr, error)) ([]netip.Addr, error) {
	var addresses []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		addresses = []netip.Addr{ip}
	} else {
		var err error
		addresses, err = lookup(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
	}
	if len(addresses) == 0 {
		return nil, problem("readiness_unowned", "native readiness requires a resolved loopback destination")
	}
	for _, ip := range addresses {
		if !ip.IsLoopback() || ip.Zone() != "" {
			return nil, problem("readiness_unowned", "native readiness destinations must resolve exclusively to loopback addresses")
		}
	}
	return addresses, nil
}

func probeAddress(kind, target string, address netip.Addr) string {
	if kind == "http" {
		u, err := url.Parse(target)
		if err != nil {
			return ""
		}
		port := u.Port()
		if port == "" {
			port = "80"
			if u.Scheme == "https" {
				port = "443"
			}
		}
		return net.JoinHostPort(u.Hostname(), port)
	}
	if strings.Contains(target, ":") {
		return target
	}
	return net.JoinHostPort(address.String(), target)
}

// Allocation provenance affects retry eligibility, never listener ownership.
func probeUsesAllocation(value v1.PlannedValue, c v1.PlannedComponent, ports map[string]int, kind, target string) bool {
	_, portText, err := net.SplitHostPort(probeAddress(kind, target, netip.MustParseAddr("127.0.0.1")))
	if err != nil {
		return false
	}
	found := false
	_ = walkPlanned(value, func(v v1.Value) error {
		r := v.Ref
		if r == nil || r.Field != "port" {
			return nil
		}
		resource := ""
		if r.Kind == "resource" {
			resource = r.Name
		}
		if r.Kind == "service" && r.Name == c.Name {
			resource = c.Ports[r.Port].Resource
		}
		for _, port := range c.Ports {
			if port.Resource == resource && portText == strconv.Itoa(ports[resource]) {
				found = true
			}
		}
		return nil
	})
	return found
}
