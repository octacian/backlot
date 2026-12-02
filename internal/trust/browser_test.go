//go:build linux

package trust

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
)

func browserFixture(t *testing.T) (context.Context, string, BrowserTarget) {
	t.Helper()
	tool, err := exec.LookPath("certutil")
	if err != nil {
		t.Skip("stock certutil missing; named browser CI gate supplies it")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return context.Background(), dir, BrowserTarget{Browser: "firefox", Store: filepath.Join(t.TempDir(), "profile"), Certutil: tool}
}

func installBrowser(t *testing.T, ctx context.Context, dir string, b BrowserTarget, ca v1.GatewayCA) v1.GatewayTrustResult {
	t.Helper()
	r, err := BrowserInstall(ctx, dir, b, ca, false)
	if err != nil || r.Browser == nil || r.Browser.Status != "trusted" {
		t.Fatal("install", r, err)
	}
	return r
}

func importBrowserRoot(t *testing.T, ctx context.Context, b BrowserTarget, ca v1.GatewayCA, name, flags string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "public.crt")
	if err := os.WriteFile(file, []byte(ca.CertificatePEM), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.run(ctx, "-A", "-n", name, "-t", flags, "-i", file); err != nil {
		t.Fatal(err)
	}
}

func TestBrowserTrustContinuityAndRetainedStatus(t *testing.T) {
	ctx, dir, b := browserFixture(t)
	a, c := browserCA(t), browserCA(t)
	a.DaemonEffective = v1.TrustObservation{Status: "trusted", Store: target(), Context: "daemon-effective", Message: "historical source observation"}
	installBrowser(t, ctx, dir, b, a)
	installBrowser(t, ctx, dir, b, c)
	for _, root := range []v1.GatewayCA{a, c} {
		r, err := BrowserStatus(ctx, dir, b, v1.GatewayCA{}, root.Fingerprint)
		if err != nil || r.Browser.Status != "trusted" || r.Host.Status != "unknown" || r.Effective.Status != "unknown" || r.CA.DaemonEffective.Status != "unknown" {
			t.Fatal("configured browser trust conflated with OS", r, err)
		}
	}
	summaries, warnings := Retained(dir)
	if len(summaries) != 2 || len(warnings) != 0 {
		t.Fatal("browser inventory", summaries, warnings)
	}
	// Installing B must retain authority to remove A; removing A must retain B.
	for _, root := range []v1.GatewayCA{a, c} {
		r, err := BrowserRetire(ctx, dir, b, root.Fingerprint, true, nil)
		if err != nil || r.Outcome != "retired" || r.Browser.Status != "untrusted" {
			t.Fatal("retire", r, err)
		}
		if len(r.Warnings) == 0 {
			t.Fatal("successful retirement omitted consumer-impact warning")
		}
	}
	if _, err := os.Stat(filepath.Join(b.Store, "key4.db")); err != nil {
		t.Fatal("retirement removed unrelated NSS database", err)
	}
}

func TestBrowserTrustExternalEffectsAndDrift(t *testing.T) {
	t.Run("preexisting", func(t *testing.T) {
		ctx, dir, b := browserFixture(t)
		ca := browserCA(t)
		if err := os.MkdirAll(b.Store, 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := b.run(ctx, "-N", "--empty-password"); err != nil {
			t.Fatal(err)
		}
		importBrowserRoot(t, ctx, b, ca, "external existing root", "C,,")
		r := installBrowser(t, ctx, dir, b, ca)
		if r.Outcome != "preserved" {
			t.Fatal(r)
		}
		r, err := BrowserRetire(ctx, dir, b, ca.Fingerprint, true, nil)
		if err != nil || r.Entry != "external-preserved" || r.Browser.Status != "trusted" {
			t.Fatal("external root adopted", r, err)
		}
	})
	t.Run("identical-reimport", func(t *testing.T) {
		ctx, dir, b := browserFixture(t)
		ca := browserCA(t)
		installBrowser(t, ctx, dir, b, ca)
		name := "Backlot SHA256 " + ca.Fingerprint
		if _, err := b.run(ctx, "-D", "-n", name); err != nil {
			t.Fatal(err)
		}
		importBrowserRoot(t, ctx, b, ca, name, "C,,")
		before, _ := os.ReadFile(b.trackingPath(dir))
		r, err := BrowserRetire(ctx, dir, b, ca.Fingerprint, true, nil)
		if err == nil || r.Browser.Status != "trusted" {
			t.Fatal("external reimport lost protection", r, err)
		}
		after, _ := os.ReadFile(b.trackingPath(dir))
		if !bytes.Equal(before, after) {
			t.Fatal("drift changed authority")
		}
		// A new install must not silently rebase earlier receipts over drift.
		if _, err := BrowserInstall(ctx, dir, b, browserCA(t), false); err == nil {
			t.Fatal("external drift adopted")
		}
	})
	t.Run("different-trust-flags", func(t *testing.T) {
		ctx, dir, b := browserFixture(t)
		ca := browserCA(t)
		if err := os.MkdirAll(b.Store, 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := b.run(ctx, "-N", "--empty-password"); err != nil {
			t.Fatal(err)
		}
		importBrowserRoot(t, ctx, b, ca, "external settings", "CT,,")
		if _, err := BrowserInstall(ctx, dir, b, ca, false); err == nil {
			t.Fatal("external settings modified")
		}
		entry, present, err := b.rootEntry(ctx, ca)
		if err != nil || !present || entry.trust != "CT,," {
			t.Fatal(entry, present, err)
		}
	})
}

func TestBrowserTrustInterruptedContinuityAndFutureReceipts(t *testing.T) {
	ctx, dir, b := browserFixture(t)
	a, c := browserCA(t), browserCA(t)
	installBrowser(t, ctx, dir, b, a)
	// This stock-tool wrapper performs the SQL effect then loses its reply.
	// The guarded outcome is that A's old ownership cannot cross the unfinished B.
	wrapper := filepath.Join(t.TempDir(), "certutil")
	script := "#!/bin/sh\n'" + strings.ReplaceAll(b.Certutil, "'", "'\\''") + "' \"$@\"\nresult=$?\ncase \" $* \" in *' -A '*) exit 1;; esac\nexit \"$result\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	faulty := b
	faulty.Certutil = wrapper
	if r, err := BrowserInstall(ctx, dir, faulty, c, false); err == nil || r.Outcome != "partial" {
		t.Fatal("lost effect not partial", r, err)
	}
	if b.observe(ctx, c).Status != "trusted" {
		t.Fatal("fault fixture did not perform actual NSS effect")
	}
	for _, root := range []v1.GatewayCA{a, c} {
		if _, err := BrowserRetire(ctx, dir, b, root.Fingerprint, true, nil); err == nil {
			t.Fatal("interrupted operation grants authority")
		}
	}
	path := b.trackingPath(dir)
	r, err := b.readTracking(path)
	if err != nil || r.Phase != "intent" {
		t.Fatal(r, err)
	}
	r.Version = 999
	if err := writeTracking(path, r); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	if _, err := BrowserInstall(ctx, dir, b, c, true); err == nil {
		t.Fatal("unsupported writer archived future receipt")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("future authority changed")
	}
	// Explicit clean tracking of a supported interrupted record can preserve,
	// but must never adopt, the root whose effect completed without a receipt.
	r.Version = 1
	if err := writeTracking(path, r); err != nil {
		t.Fatal(err)
	}
	installed, err := BrowserInstall(ctx, dir, b, c, true)
	if err != nil || installed.Outcome != "preserved" {
		t.Fatal(installed, err)
	}
	retired, err := BrowserRetire(ctx, dir, b, c.Fingerprint, true, nil)
	if err != nil || retired.Entry != "external-preserved" {
		t.Fatal("clean tracking adopted uncertain root", retired, err)
	}
}

func TestBrowserTrustTargetAndPermissionBoundaries(t *testing.T) {
	ctx, dir, b := browserFixture(t)
	ca := browserCA(t)
	invalid := b
	invalid.Store = "relative"
	if _, err := BrowserInstall(ctx, dir, invalid, ca, false); err == nil {
		t.Fatal("relative target accepted")
	}
	real := t.TempDir()
	if err := os.Symlink(real, b.Store); err != nil {
		t.Fatal(err)
	}
	if _, err := BrowserInstall(ctx, dir, b, ca, false); err == nil {
		t.Fatal("symlink store accepted")
	}
	if err := os.Remove(b.Store); err != nil {
		t.Fatal(err)
	}
	installBrowser(t, ctx, dir, b, ca)
	if _, err := BrowserRetire(ctx, dir, b, ca.Fingerprint, false, nil); err == nil {
		t.Fatal("impact acknowledgement omitted")
	}
	path := b.trackingPath(dir)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]json.RawMessage
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	record["unsupported_field"] = json.RawMessage(`true`)
	data, _ = json.Marshal(record)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := BrowserRetire(ctx, dir, b, ca.Fingerprint, true, nil); err == nil {
		t.Fatal("unknown receipt fields accepted")
	}
}

func browserCA(t *testing.T) v1.GatewayCA {
	t.Helper()
	ca := publicCA(t, false)
	block, _ := pem.Decode([]byte(ca.CertificatePEM))
	template, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatal(err)
	}
	template.SerialNumber = serial
	template.Subject.CommonName = "browser fixture " + serial.String()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template.PublicKey = &key.PublicKey
	template.RawSubject = nil
	template.SubjectKeyId = nil
	template.AuthorityKeyId = nil
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(der)
	ca.CertificatePEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	ca.Fingerprint = hex.EncodeToString(hash[:])
	return ca
}
