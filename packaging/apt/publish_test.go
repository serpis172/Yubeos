// Package apt tests the apt repository builder (A-04). It needs gpg, dpkg-deb and dpkg-scanpackages (or
// apt-ftparchive); when one is missing the test skips, because the VM lab still runs the real apt-get install.
package apt

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func need(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		if _, err := exec.LookPath(n); err != nil {
			t.Skipf("%s not installed", n)
		}
	}
}

func run(t *testing.T, env []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}

func TestPublishBuildsASignedRepository(t *testing.T) {
	need(t, "gpg", "dpkg-deb", "dpkg-scanpackages")

	work := t.TempDir()
	// A throwaway signing key: no passphrase, isolated GNUPGHOME, removed with the test directory.
	gnupg := filepath.Join(work, "gnupg")
	if err := os.MkdirAll(gnupg, 0o700); err != nil {
		t.Fatal(err)
	}
	env := []string{"GNUPGHOME=" + gnupg}
	run(t, env, "gpg", "--batch", "--pinentry-mode", "loopback", "--passphrase", "",
		"--quick-generate-key", "Yubeos Apt Test <apt-test@example.invalid>", "rsa2048", "sign", "never")
	fpr := strings.TrimSpace(run(t, env, "gpg", "--batch", "--with-colons", "--list-secret-keys",
		"--with-fingerprint"))
	var key string
	for _, line := range strings.Split(fpr, "\n") {
		if strings.HasPrefix(line, "fpr:") {
			key = strings.Split(line, ":")[9]
			break
		}
	}
	if key == "" {
		t.Fatalf("no key fingerprint in:\n%s", fpr)
	}

	// A minimal .deb, built with dpkg-deb exactly like make deb does.
	stage := filepath.Join(work, "stage")
	for _, d := range []string{"DEBIAN", "usr/bin"} {
		if err := os.MkdirAll(filepath.Join(stage, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(stage, "DEBIAN", "control"),
		[]byte("Package: yubeos\nVersion: 0.9.0\nArchitecture: amd64\nMaintainer: Test <t@example.invalid>\nDescription: test package\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "usr/bin/yubeos-test"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	deb := filepath.Join(work, "yubeos_0.9.0_amd64.deb")
	run(t, nil, "dpkg-deb", "--root-owner-group", "--build", stage, deb)

	out := filepath.Join(work, "out")
	script := filepath.Join("..", "..", "packaging", "apt", "publish.sh")
	run(t, append(env, "APT_OUT="+out, "APT_GPG_KEY="+key), "bash", script, deb)

	for _, f := range []string{
		"pool/main/yubeos_0.9.0_amd64.deb",
		"dists/stable/Release", "dists/stable/Release.gpg", "dists/stable/InRelease",
		"dists/stable/main/binary-amd64/Packages", "dists/stable/main/binary-amd64/Packages.gz",
	} {
		if fi, err := os.Stat(filepath.Join(out, f)); err != nil || fi.Size() == 0 {
			t.Errorf("missing or empty %s: %v", f, err)
		}
	}
	packages, err := os.ReadFile(filepath.Join(out, "dists/stable/main/binary-amd64/Packages"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(packages), "Package: yubeos") || !strings.Contains(string(packages), "Filename: pool/main/yubeos_0.9.0_amd64.deb") {
		t.Fatalf("Packages does not describe the deb:\n%s", packages)
	}
	release, err := os.ReadFile(filepath.Join(out, "dists/stable/Release"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Origin: Yubeos", "Suite: stable", "Components: main", "SHA256:", "main/binary-amd64/Packages"} {
		if !strings.Contains(string(release), want) {
			t.Errorf("Release missing %q:\n%s", want, release)
		}
	}
	// The signature verifies against the key and covers the Release file.
	run(t, env, "gpg", "--batch", "--verify", filepath.Join(out, "dists/stable/InRelease"))
	run(t, env, "gpg", "--batch", "--verify", filepath.Join(out, "dists/stable/Release.gpg"), filepath.Join(out, "dists/stable/Release"))
}

func TestPublishRequiresASigningKey(t *testing.T) {
	need(t, "gpg", "dpkg-deb", "dpkg-scanpackages")
	work := t.TempDir()
	stage := filepath.Join(work, "stage")
	if err := os.MkdirAll(filepath.Join(stage, "DEBIAN"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "DEBIAN", "control"),
		[]byte("Package: yubeos\nVersion: 0.9.0\nArchitecture: amd64\nMaintainer: Test <t@example.invalid>\nDescription: test package\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	deb := filepath.Join(work, "yubeos_0.9.0_amd64.deb")
	run(t, nil, "dpkg-deb", "--root-owner-group", "--build", stage, deb)
	cmd := exec.Command("bash", filepath.Join("..", "..", "packaging", "apt", "publish.sh"), deb)
	cmd.Env = append(os.Environ(), "APT_OUT="+filepath.Join(work, "out"), "GNUPGHOME="+filepath.Join(work, "emptygnupg"))
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "must be signed") {
		t.Fatalf("want a signing error, got err=%v\n%s", err, out)
	}
}
