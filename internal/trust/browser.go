package trust

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/localipc"
)

// BrowserTarget selects one Linux NSS SQL database. The caller must arrange that
// the browser actually uses it and keep browsers closed during mutations.
type BrowserTarget struct {
	// Browser names the intended consumer, chromium or firefox; it does not discover profiles.
	Browser string
	// Store is an absolute NSS SQL database directory, not a browser executable.
	Store string
	// Certutil optionally selects an absolute stock NSS tool; empty searches PATH.
	Certutil string
}

// Validate checks the explicit target before contacting a daemon or changing files.
func (b BrowserTarget) Validate() error {
	if runtime.GOOS != "linux" {
		return problem("browser trust commands support Linux only; macOS uses explicit OS trust")
	}
	if (b.Browser != "chromium" && b.Browser != "firefox") || !filepath.IsAbs(b.Store) || filepath.Clean(b.Store) != b.Store || (b.Certutil != "" && !filepath.IsAbs(b.Certutil)) {
		return &v1.PlanError{Code: "invalid_arguments", Message: "select --browser chromium|firefox and an absolute clean --store NSS directory; --certutil must be absolute"}
	}
	return nil
}

// browserTracking atomically carries evidence continuity for all roots in a store.
// An intent fences every root: interruption never publishes a new snapshot as
// authority for earlier effects without verifying their unchanged certificates.
type browserTracking struct {
	Version  int           `json:"version"`
	Store    string        `json:"store"`
	Phase    string        `json:"phase"`
	Snapshot string        `json:"snapshot"`
	Roots    []browserRoot `json:"roots"`
}
type browserRoot struct {
	CA       v1.GatewayCA `json:"ca"`
	Nickname string       `json:"nickname"`
	Owned    bool         `json:"owned"`
	Retired  bool         `json:"retired"`
}

func (b BrowserTarget) trackingPath(dir string) string {
	sum := sha256.Sum256([]byte(b.Store))
	return filepath.Join(dir, "browser-"+hex.EncodeToString(sum[:])+".json")
}

func (b BrowserTarget) run(ctx context.Context, args ...string) ([]byte, error) {
	tool := b.Certutil
	if tool == "" {
		tool = "certutil"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, append([]string{"-d", "sql:" + b.Store}, args...)...)
	// Password-protected databases require manual handling, not an interactive prompt.
	cmd.Stdin = strings.NewReader("")
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, errors.Join(ctx.Err(), problem("NSS certutil failed; keep the store and receipt, close browsers and inspect with the stock tool"))
	}
	if stdout.Len() > 1<<20 {
		return nil, problem("NSS tool output exceeds the supported store limit")
	}
	return stdout.Bytes(), nil
}

func (b BrowserTarget) snapshot() (string, error) {
	if err := localipc.Directory(b.Store, false); err != nil {
		return "", err
	}
	directory, err := os.Lstat(b.Store)
	if err != nil {
		return "", err
	}
	identity, err := localipc.Identity(directory)
	if err != nil {
		return "", err
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(filepath.Join(b.Store, "cert9.db"+suffix)); !os.IsNotExist(err) {
			return "", problem("NSS database has pending or uncertain SQLite work; close browsers and inspect before mutation")
		}
	}
	path := filepath.Join(b.Store, "cert9.db")
	if err := localipc.File(path, false); err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	fileIdentity, err := browserFileIdentity(info)
	if err != nil {
		return "", err
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	// Bound accepted database size rather than buffering an arbitrary profile file.
	size, err := io.Copy(hash, io.LimitReader(file, 64<<20+1))
	if err != nil || size > 64<<20 {
		return "", problem("NSS database exceeds supported size or cannot be read")
	}
	return fmt.Sprintf("%s:%s:%x", identity, fileIdentity, hash.Sum(nil)), nil
}

func (b BrowserTarget) readTracking(path string) (browserTracking, error) {
	var r browserTracking
	if err := localipc.File(path, false); err != nil {
		return r, err
	}
	file, err := os.Open(path)
	if err != nil {
		return r, err
	}
	defer func() { _ = file.Close() }()
	decoder := json.NewDecoder(io.LimitReader(file, 1<<20))
	decoder.DisallowUnknownFields()
	err = decoder.Decode(&r)
	if r.Version != 0 && r.Version != 1 {
		return r, &v1.PlanError{Code: "trust_receipt_version", Message: "unsupported browser receipt version preserved unchanged"}
	}
	var extra any
	if err != nil || decoder.Decode(&extra) != io.EOF || r.Version != 1 || r.Store != b.Store || len(r.Roots) > 128 || (r.Phase != "intent" && r.Phase != "installed") {
		return r, problem("damaged browser tracking preserved; no removal authority inferred")
	}
	seen := make(map[string]bool)
	for _, root := range r.Roots {
		if root.CA.Validate() != nil || root.Nickname == "" || seen[root.CA.Fingerprint] {
			return r, problem("invalid browser root provenance preserved")
		}
		seen[root.CA.Fingerprint] = true
	}
	return r, nil
}

type nssEntry struct{ nickname, trust string }

// entries parses only the documented certutil nickname/trust listing. Unknown
// output stops mutation instead of treating an unobserved certificate as absent.
func (b BrowserTarget) entries(ctx context.Context) ([]nssEntry, error) {
	data, err := b.run(ctx, "-L")
	if err != nil {
		return nil, err
	}
	var entries []nssEntry
	header := false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.Contains(line, "SSL,S/MIME,JAR/XPI") {
			header = true
			continue
		}
		if !header {
			continue
		}
		end := strings.LastIndexAny(line, " \t")
		if end < 1 {
			return nil, problem("unsupported NSS listing; no effects authorized")
		}
		name, flags := strings.TrimSpace(line[:end]), strings.TrimSpace(line[end+1:])
		if name == "" || len(strings.Split(flags, ",")) != 3 {
			return nil, problem("ambiguous NSS listing; no effects authorized")
		}
		entries = append(entries, nssEntry{name, flags})
		if len(entries) > 128 {
			return nil, problem("NSS store exceeds 128 supported certificate entries")
		}
	}
	if !header {
		return nil, problem("unsupported NSS listing header")
	}
	return entries, nil
}

func (b BrowserTarget) rootEntry(ctx context.Context, ca v1.GatewayCA) (nssEntry, bool, error) {
	entries, err := b.entries(ctx)
	if err != nil {
		return nssEntry{}, false, err
	}
	var found nssEntry
	present := false
	for _, entry := range entries {
		data, err := b.run(ctx, "-L", "-n", entry.nickname, "-a")
		if err != nil {
			return found, false, err
		}
		block, _ := pem.Decode(data)
		if block == nil || block.Type != "CERTIFICATE" {
			return found, false, problem("NSS entry certificate could not be decoded")
		}
		hash := sha256.Sum256(block.Bytes)
		if hex.EncodeToString(hash[:]) == ca.Fingerprint {
			if present {
				return found, false, problem("duplicate NSS root aliases require manual handling")
			}
			found, present = entry, true
		}
	}
	return found, present, nil
}

func browserObservation(b BrowserTarget) v1.TrustObservation {
	return v1.TrustObservation{Status: "unknown", Store: "linux:nss:" + b.Store, Context: "browser", ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), Message: "configured NSS trust is separate from browser store selection and actual HTTPS readiness"}
}

func (b BrowserTarget) observe(ctx context.Context, ca v1.GatewayCA) v1.TrustObservation {
	result := browserObservation(b)
	if b.Validate() != nil || ca.Validate() != nil {
		return result
	}
	if _, err := b.snapshot(); err != nil {
		if os.IsNotExist(err) {
			result.Status = "untrusted"
		}
		return result
	}
	entry, present, err := b.rootEntry(ctx, ca)
	if err != nil {
		return result
	}
	result.Status = "untrusted"
	if present && strings.Contains(strings.Split(entry.trust, ",")[0], "C") {
		result.Status = "trusted"
	}
	return result
}

func (b BrowserTarget) result(ctx context.Context, ca v1.GatewayCA, action string) v1.GatewayTrustResult {
	observation := b.observe(ctx, ca)
	return v1.GatewayTrustResult{APIVersion: v1.Version, Action: action, CA: ca, Host: v1.TrustObservation{Status: "unknown", Store: target(), Context: "os", Message: "browser-targeted command does not observe or change OS trust"}, Effective: v1.TrustObservation{Status: "unknown", Store: target(), Context: "daemon-effective", Message: "browser-targeted command does not establish daemon-effective trust"}, Browser: &observation, Outcome: "observed"}
}

// BrowserStatus observes a supplied root or an exact retained root without effects.
func BrowserStatus(ctx context.Context, dir string, b BrowserTarget, ca v1.GatewayCA, fingerprint string) (v1.GatewayTrustResult, error) {
	if err := b.Validate(); err != nil {
		return fail(b.result(ctx, ca, "status"), err)
	}
	if fingerprint != "" {
		r, err := b.readTracking(b.trackingPath(dir))
		if err != nil {
			return fail(b.result(ctx, ca, "status"), err)
		}
		for _, root := range r.Roots {
			if root.CA.Fingerprint == fingerprint {
				ca = root.CA
				ca.DaemonEffective = v1.TrustObservation{Status: "unknown", Store: target(), Context: "daemon-effective", Message: "retained receipt does not observe a live daemon environment"}
				break
			}
		}
		if ca.Fingerprint != fingerprint || !validFingerprint(fingerprint) {
			return fail(b.result(ctx, ca, "status"), problem("no retained browser root matches fingerprint"))
		}
	}
	result := b.result(ctx, ca, "status")
	if err := ca.Validate(); err != nil {
		return fail(result, err)
	}
	result.Receipt = b.trackingPath(dir)
	return result, nil
}

// verifyContinuity never adopts a changed store as proof for earlier effects.
func (b BrowserTarget) verifyContinuity(ctx context.Context, r browserTracking) error {
	snapshot, err := b.snapshot()
	if err != nil || r.Phase != "installed" || r.Snapshot == "" || r.Snapshot != snapshot {
		return problem("NSS database drift or unfinished effects; preserve tracking and use manual recovery, or explicitly start new tracking without adopting old effects")
	}
	for _, root := range r.Roots {
		if !root.Owned || root.Retired {
			continue
		}
		entry, present, err := b.rootEntry(ctx, root.CA)
		if err != nil || !present || entry.nickname != root.Nickname || entry.trust != "C,," {
			return problem("previously owned NSS root changed; no new authority inferred")
		}
	}
	return nil
}

// BrowserInstall journals one explicit NSS effect and carries forward only proven
// earlier ownership. Unknown versions and external drift are preserved unchanged.
func BrowserInstall(ctx context.Context, dir string, b BrowserTarget, ca v1.GatewayCA, fresh bool) (result v1.GatewayTrustResult, resultErr error) {
	result = b.result(ctx, ca, "install")
	result.Outcome = "unknown"
	if err := b.Validate(); err != nil {
		return fail(result, err)
	}
	if err := ca.Validate(); err != nil {
		return fail(result, err)
	}
	block, _ := pem.Decode([]byte(ca.CertificatePEM))
	certificate, _ := x509.ParseCertificate(block.Bytes)
	now := time.Now()
	if now.Before(certificate.NotBefore) || now.After(certificate.NotAfter) {
		return fail(result, problem("only currently valid managed roots can be installed; retained expired roots remain available for retirement"))
	}
	lock, err := lockTracking(dir)
	if err != nil {
		return fail(result, err)
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	path := b.trackingPath(dir)
	result.Receipt = path
	r, err := b.readTracking(path)
	var detail *v1.PlanError
	if errors.As(err, &detail) && detail.Code == "trust_receipt_version" {
		return fail(result, err)
	}
	if fresh {
		if _, statErr := os.Lstat(path); statErr == nil {
			if err := os.Rename(path, path+".preserved-"+time.Now().UTC().Format("20060102T150405.000000000")); err != nil {
				return fail(result, err)
			}
		} else if !os.IsNotExist(statErr) {
			return fail(result, statErr)
		}
		r = browserTracking{}
	} else if err == nil {
		if err := b.verifyContinuity(ctx, r); err != nil {
			return fail(result, err)
		}
	} else if !os.IsNotExist(err) {
		return fail(result, err)
	}
	if r.Version == 0 {
		r = browserTracking{Version: 1, Store: b.Store, Phase: "installed"}
		// Creating database files grants no authority to delete the directory or keys.
		if err := localipc.Directory(b.Store, true); err != nil {
			return fail(result, err)
		}
		if _, err := os.Lstat(filepath.Join(b.Store, "cert9.db")); os.IsNotExist(err) {
			result.Outcome = "partial"
			if err := writeTracking(path, browserTracking{Version: 1, Store: b.Store, Phase: "intent"}); err != nil {
				return fail(result, err)
			}
			if _, err := b.run(ctx, "-N", "--empty-password"); err != nil {
				return fail(result, err)
			}
		}
		if _, err := b.snapshot(); err != nil {
			return fail(result, err)
		}
	}
	for _, root := range r.Roots {
		if root.CA.Fingerprint == ca.Fingerprint && !root.Retired {
			result.Outcome = "preserved"
			if result.Browser.Status != "trusted" {
				return fail(result, problem("existing exact NSS root is not trusted; external settings preserved"))
			}
			return result, nil
		}
	}
	if len(r.Roots) >= 128 {
		return fail(result, problem("browser receipt root limit reached"))
	}
	entry, present, err := b.rootEntry(ctx, ca)
	if err != nil {
		return fail(result, err)
	}
	root := browserRoot{CA: ca, Nickname: "Backlot SHA256 " + ca.Fingerprint}
	if present {
		if entry.trust != "C,," {
			return fail(result, problem("existing exact root has external trust settings; preserved unchanged for manual handling"))
		}
		root.Nickname = entry.nickname
	} else {
		entries, err := b.entries(ctx)
		if err != nil {
			return fail(result, err)
		}
		for _, e := range entries {
			if e.nickname == root.Nickname {
				return fail(result, problem("NSS nickname conflict preserved"))
			}
		}
	}
	// Retired roots can be explicitly reinstalled, but get no old ownership.
	for i, old := range r.Roots {
		if old.CA.Fingerprint == ca.Fingerprint {
			r.Roots = append(r.Roots[:i], r.Roots[i+1:]...)
			break
		}
	}
	r.Phase = "intent"
	result.Outcome = "partial"
	if err := writeTracking(path, r); err != nil {
		return fail(result, err)
	}
	if !present {
		staged, err := os.CreateTemp(dir, ".public-browser-ca-*")
		if err != nil {
			return fail(result, err)
		}
		defer func() { resultErr = errors.Join(resultErr, os.Remove(staged.Name())) }()
		_, writeErr := staged.WriteString(ca.CertificatePEM)
		if err := errors.Join(writeErr, staged.Close()); err != nil {
			return fail(result, err)
		}
		if _, err := b.run(ctx, "-A", "-n", root.Nickname, "-t", "C,,", "-i", staged.Name()); err != nil {
			return fail(result, err)
		}
		root.Owned = true
	}
	entry, present, err = b.rootEntry(ctx, ca)
	if err != nil || !present || entry.nickname != root.Nickname || entry.trust != "C,," {
		return fail(result, problem("NSS installation postcondition unproven; retain intent for manual recovery"))
	}
	r.Roots = append(r.Roots, root)
	if err := b.complete(ctx, path, &r); err != nil {
		return fail(result, err)
	}
	result = b.result(ctx, ca, "install")
	result.Receipt = path
	result.Outcome = "installed"
	if !root.Owned {
		result.Outcome = "preserved"
		result.Entry = "external-preserved"
	}
	return result, nil
}

func (b BrowserTarget) complete(ctx context.Context, path string, r *browserTracking) error {
	// Verify every earlier root before publishing one atomic continuity snapshot.
	for _, root := range r.Roots {
		if !root.Owned || root.Retired {
			continue
		}
		entry, present, err := b.rootEntry(ctx, root.CA)
		if err != nil || !present || entry.nickname != root.Nickname || entry.trust != "C,," {
			return problem("previous NSS effect not preserved; intent retained for manual recovery")
		}
	}
	snapshot, err := b.snapshot()
	if err != nil {
		return err
	}
	r.Snapshot = snapshot
	r.Phase = "installed"
	return writeTracking(path, *r)
}

// BrowserRetire removes only a completed, still-proven NSS certificate effect.
// The whole target stays fenced after interruption; acknowledgement never adopts drift.
func BrowserRetire(ctx context.Context, dir string, b BrowserTarget, fingerprint string, ack bool, replacement *v1.GatewayCA) (result v1.GatewayTrustResult, resultErr error) {
	result = b.result(ctx, v1.GatewayCA{}, "retire")
	result.Outcome = "unknown"
	if err := b.Validate(); err != nil {
		return fail(result, err)
	}
	if !ack || !validFingerprint(fingerprint) {
		return fail(result, problem("retirement requires exact fingerprint and --acknowledge-impact; ownership is still required"))
	}
	lock, err := lockTracking(dir)
	if err != nil {
		return fail(result, err)
	}
	defer func() { resultErr = errors.Join(resultErr, lock.Close()) }()
	path := b.trackingPath(dir)
	r, err := b.readTracking(path)
	if err != nil {
		return fail(result, err)
	}
	index := -1
	for i, root := range r.Roots {
		if root.CA.Fingerprint == fingerprint {
			index = i
			break
		}
	}
	if index < 0 {
		return fail(result, problem("no retained browser root matches fingerprint"))
	}
	root := r.Roots[index]
	result = b.result(ctx, root.CA, "retire")
	result.Receipt = path
	result.Warnings = []string{"retirement may break known and unknown browser consumers; other stores can retain trust"}
	if err := b.verifyContinuity(ctx, r); err != nil {
		return fail(result, err)
	}
	if replacement != nil && (replacement.Validate() != nil || replacement.Fingerprint == fingerprint || b.observe(ctx, *replacement).Status != "trusted") {
		return fail(result, problem("replacement must be a different validated root trusted in this same NSS store"))
	}
	if root.Retired {
		result.Outcome = "retired"
		return result, nil
	}
	if !root.Owned {
		result.Outcome = "preserved"
		result.Entry = "external-preserved"
		return result, nil
	}
	r.Phase = "intent"
	result.Outcome = "partial"
	if err := writeTracking(path, r); err != nil {
		return fail(result, err)
	}
	if _, err := b.run(ctx, "-D", "-n", root.Nickname); err != nil {
		return fail(result, err)
	}
	_, present, err := b.rootEntry(ctx, root.CA)
	if err != nil || present {
		return fail(result, problem("NSS retirement postcondition unproven; intent retained"))
	}
	r.Roots[index].Retired = true
	if err := b.complete(ctx, path, &r); err != nil {
		return fail(result, err)
	}
	warnings := result.Warnings
	result = b.result(ctx, root.CA, "retire")
	result.Warnings = warnings
	result.Receipt = path
	result.Outcome = "retired"
	result.Entry = "owned-effects-removed"
	return result, nil
}

// retainedBrowser exposes bounded root summaries without granting current authority.
func retainedBrowser(path string) ([]v1.TrustReceiptSummary, error) {
	if err := localipc.File(path, false); err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(file, 1<<20))
	err = errors.Join(readErr, file.Close())
	if err != nil {
		return nil, err
	}
	var hint struct {
		Store string `json:"store"`
	}
	if json.Unmarshal(data, &hint) != nil || !filepath.IsAbs(hint.Store) {
		return nil, problem("invalid browser receipt target")
	}
	b := BrowserTarget{Store: hint.Store}
	if b.trackingPath(filepath.Dir(path)) != path {
		return nil, problem("browser receipt target digest mismatch")
	}
	r, err := b.readTracking(path)
	if err != nil {
		return nil, err
	}
	var summaries []v1.TrustReceiptSummary
	for _, root := range r.Roots {
		phase := r.Phase
		if phase == "installed" && root.Retired {
			phase = "retired"
		}
		summaries = append(summaries, v1.TrustReceiptSummary{Fingerprint: root.CA.Fingerprint, Sources: []string{root.CA.StateDirectory}, Store: "linux:nss:" + r.Store, Phase: phase, OwnedEffects: phase == "installed" && root.Owned})
	}
	return summaries, nil
}
