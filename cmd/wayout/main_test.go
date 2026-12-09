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
