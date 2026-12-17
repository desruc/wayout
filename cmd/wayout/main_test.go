package main

import (
	"bytes"
	"testing"
)

func TestRunPrintsVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer

	exitCode := run([]string{"--version"}, nil, "v1.2.3", &stdout, &stderr)

	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", exitCode, stderr.String())
	}
	if got, want := stdout.String(), "wayout v1.2.3\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
}

func TestRunWithoutArgumentsPrintsUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer

	exitCode := run(nil, nil, "v1.2.3", &stdout, &stderr)

	if exitCode != 2 {
		t.Errorf("exit code = %d, want 2", exitCode)
	}
	if !bytes.Contains(stderr.Bytes(), []byte("-version")) {
		t.Errorf("stderr does not list the version flag: %q", stderr.String())
	}
}

func TestRunRejectsUnexpectedArgument(t *testing.T) {
	var stdout, stderr bytes.Buffer

	exitCode := run([]string{"--version", "extra"}, nil, "v1.2.3", &stdout, &stderr)

	if exitCode != 2 {
		t.Errorf("exit code = %d, want 2", exitCode)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing", stdout.String())
	}
	if !bytes.Contains(stderr.Bytes(), []byte(`unexpected argument "extra"`)) {
		t.Errorf("stderr does not name the argument: %q", stderr.String())
	}
}

func TestRunRejectsInvalidConfiguration(t *testing.T) {
	var stdout, stderr bytes.Buffer

	exitCode := run(nil, []string{"WAYOUT_RETENTON=7d"}, "v1.2.3", &stdout, &stderr)

	if exitCode != 2 {
		t.Errorf("exit code = %d, want 2", exitCode)
	}
	if !bytes.Contains(stderr.Bytes(), []byte("unknown variable WAYOUT_RETENTON")) {
		t.Errorf("stderr does not name the variable: %q", stderr.String())
	}
}

func TestRunLogsOutwardFeatures(t *testing.T) {
	var stdout, stderr bytes.Buffer
	environ := []string{
		"WAYOUT_PROXY_PROBE=false",
		"WAYOUT_IP_PROVIDERS_TUNNEL=https://user:secret@ip.example.com/,http://192.0.2.10/ip",
	}

	run(nil, environ, "v1.2.3", &stdout, &stderr)

	want := `level=INFO msg="outward-touching features" proxy_probe=false exit_ip_check=true ip_providers_direct=https://am.i.mullvad.net/ip,https://v4.ident.me/,https://ipv4.seeip.org/ ip_providers_tunnel=https://user:xxxxx@ip.example.com/,http://<redacted>/ip`
	if !bytes.Contains(stderr.Bytes(), []byte(want)) {
		t.Errorf("stderr = %q, want it to contain %q", stderr.String(), want)
	}
}

func TestRunSnapshotAndSanitiseRejectInvalidArguments(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{"snapshot without a folder", []string{"snapshot"}, "want exactly one folder"},
		{"raw snapshot without a folder", []string{"snapshot", "--raw"}, "want exactly one folder"},
		{"sanitise without the output folder", []string{"sanitise", "raw"}, "want the raw snapshot's folder and a folder"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			exitCode := run(test.args, nil, "v1.2.3", &stdout, &stderr)

			if exitCode != 2 {
				t.Errorf("exit code = %d, want 2", exitCode)
			}
			if !bytes.Contains(stderr.Bytes(), []byte(test.wantStderr)) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), test.wantStderr)
			}
		})
	}
}
