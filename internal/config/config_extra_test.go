package config

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func writeExtraConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAdmissionTimeoutOrDefault(t *testing.T) {
	if got := (Config{}).AdmissionTimeoutOrDefault(); got != DefaultAdmissionTimeout {
		t.Fatalf("unset = %v, want %v", got, DefaultAdmissionTimeout)
	}
	zero := Duration(0)
	if got := (Config{AdmissionTimeout: &zero}).AdmissionTimeoutOrDefault(); got != 0 {
		t.Fatalf("explicit zero = %v, want 0", got)
	}
	d := Duration(5)
	if got := (Config{AdmissionTimeout: &d}).AdmissionTimeoutOrDefault(); got != 5 {
		t.Fatalf("configured = %v, want 5", got)
	}
}

func TestAdmissionWeightConfigured(t *testing.T) {
	if got := (ModelConfig{Weight: floatPtrTest(2.5)}).AdmissionWeight(); got != 2.5 {
		t.Fatalf("AdmissionWeight = %v, want 2.5", got)
	}
}

func TestDurationUnmarshalErrors(t *testing.T) {
	var d Duration
	// A string that is not a duration.
	if err := d.UnmarshalYAML(&yaml.Node{Tag: "!!str", Value: "soon"}); err == nil || !strings.Contains(err.Error(), "invalid duration") {
		t.Fatalf("string err = %v", err)
	}
	// An integer tag whose value does not parse.
	if err := d.UnmarshalYAML(&yaml.Node{Tag: "!!int", Value: "not-a-number"}); err == nil || !strings.Contains(err.Error(), "invalid duration") {
		t.Fatalf("int err = %v", err)
	}
	// Any other tag is rejected outright.
	if err := d.UnmarshalYAML(&yaml.Node{Tag: "!!bool", Value: "true"}); err == nil || !strings.Contains(err.Error(), "expected a duration") {
		t.Fatalf("tag err = %v", err)
	}
}

func TestValidateImageConfigNegativeRescale(t *testing.T) {
	neg := -1.0
	err := validateImageConfig("m", ImageConfig{Rescale: &neg})
	if err == nil || !strings.Contains(err.Error(), "rescale") {
		t.Fatalf("err = %v, want a rescale error", err)
	}
}

func TestValidateScriptConfigUnencodable(t *testing.T) {
	err := validateScriptConfig("m", ScriptEntry{Path: "s.lua", Config: map[string]any{"bad": make(chan int)}})
	if err == nil || !strings.Contains(err.Error(), "not encodable") {
		t.Fatalf("err = %v, want a marshal error", err)
	}
}

func TestCheckFiniteNumbersInSlice(t *testing.T) {
	if err := checkFiniteNumbers([]any{math.NaN()}); err == nil || !strings.Contains(err.Error(), "non-finite") {
		t.Fatalf("err = %v, want a non-finite error", err)
	}
}

func TestValidateAdmissionAndShutdownTimeouts(t *testing.T) {
	neg := Duration(-1)
	if err := (&Config{AdmissionTimeout: &neg}).validate(); err == nil || !strings.Contains(err.Error(), "admission_timeout") {
		t.Fatalf("admission err = %v", err)
	}
	if err := (&Config{ShutdownTimeout: -1}).validate(); err == nil || !strings.Contains(err.Error(), "shutdown_timeout") {
		t.Fatalf("shutdown err = %v", err)
	}
}

func TestValidateMemorySettingInvalidSize(t *testing.T) {
	if err := validateMemorySetting("memory", "not-a-size", true); err == nil || !strings.Contains(err.Error(), "auto, a positive size") {
		t.Fatalf("auto err = %v", err)
	}
	if err := validateMemorySetting("memory", "not-a-size", false); err == nil || !strings.Contains(err.Error(), "positive size or percentage") {
		t.Fatalf("strict err = %v", err)
	}
}

func TestTelemetryOverlayNonPositiveInterval(t *testing.T) {
	if _, err := (TelemetryConfig{Interval: "0s"}).Overlay(); err == nil || !strings.Contains(err.Error(), "positive") {
		t.Fatalf("err = %v, want a positivity error", err)
	}
}

func TestBuildTelemetryFlagsBranches(t *testing.T) {
	if _, err := buildTelemetryFlags("", "nope", nil, "", "", false); err == nil || !strings.Contains(err.Error(), "parsing -otel-interval") {
		t.Fatalf("parse err = %v", err)
	}
	if _, err := buildTelemetryFlags("", "0s", nil, "", "", false); err == nil || !strings.Contains(err.Error(), "positive") {
		t.Fatalf("interval err = %v", err)
	}
	o, err := buildTelemetryFlags("", "", stringList{"a=b"}, "", "host-x", true)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if o.Host == nil || *o.Host != "host-x" {
		t.Fatalf("host = %v", o.Host)
	}
	if o.Disabled == nil || !*o.Disabled {
		t.Fatalf("disabled = %v", o.Disabled)
	}
}

func TestLoadRejectsInvalidExecutionMode(t *testing.T) {
	path := writeExtraConfig(t, "models:\n  m:\n    model_repo: repo\n    execution_mode: sideways\n")
	if _, err := loadFile(path); err == nil || !strings.Contains(err.Error(), "execution_mode") {
		t.Fatalf("err = %v, want an execution_mode error", err)
	}
}

func TestParseFlagsConfigLoadFailure(t *testing.T) {
	_, err := ParseFlags([]string{"-config", filepath.Join(t.TempDir(), "missing.yaml")})
	if err == nil || !strings.Contains(err.Error(), "loading config") {
		t.Fatalf("err = %v, want a loading-config error", err)
	}
}

func TestParseFlagsCacheBoolErrors(t *testing.T) {
	base := []string{"-model", "m", "-model-repo", "repo"}
	if _, err := ParseFlags(append(append([]string{}, base...), "-cache-load", "nope")); err == nil || !strings.Contains(err.Error(), "-cache-load") {
		t.Fatalf("cache-load err = %v", err)
	}
	if _, err := ParseFlags(append(append([]string{}, base...), "-cache-save-on-shutdown", "nope")); err == nil || !strings.Contains(err.Error(), "-cache-save-on-shutdown") {
		t.Fatalf("cache-save err = %v", err)
	}
}

func TestParseFlagsThreadCounts(t *testing.T) {
	fc, err := ParseFlags([]string{
		"-model", "m", "-model-repo", "repo",
		"-model-intra-op-threads", "4",
		"-model-inter-op-threads", "2",
	})
	if err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	m := fc.Models["m"]
	if m.IntraOpThreads != 4 {
		t.Fatalf("intra = %v", m.IntraOpThreads)
	}
	if m.InterOpThreads != 2 {
		t.Fatalf("inter = %v", m.InterOpThreads)
	}
}

func TestParseFlagsTelemetryIntervalError(t *testing.T) {
	_, err := ParseFlags([]string{"-model", "m", "-model-repo", "repo", "-otel-interval", "nope"})
	if err == nil || !strings.Contains(err.Error(), "-otel-interval") {
		t.Fatalf("err = %v, want an -otel-interval error", err)
	}
}

func TestModelConfigValidateRepoSkipsFiles(t *testing.T) {
	if err := (&ModelConfig{ModelRepo: "org/repo"}).Validate(); err != nil {
		t.Fatalf("Validate(repo) = %v", err)
	}
}

func TestLoadRejectsFractionalShutdownTimeout(t *testing.T) {
	path := writeExtraConfig(t, "models:\n  m:\n    model_repo: repo\nshutdown_timeout: 1.5\n")
	if _, err := loadFile(path); err == nil || !strings.Contains(err.Error(), "shutdown_timeout") {
		t.Fatalf("err = %v, want a shutdown_timeout error", err)
	}
}

func TestShutdownTimeoutRejectsNegative(t *testing.T) {
	var st ShutdownTimeout
	if err := st.UnmarshalYAML(&yaml.Node{Tag: "!!int", Value: "-1"}); err == nil {
		t.Fatal("negative shutdown_timeout accepted")
	}
	if got := time.Duration(st); got != 0 {
		t.Fatalf("value after rejected decode = %v", got)
	}
}
