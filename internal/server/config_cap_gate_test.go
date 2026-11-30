package server

import (
	"strings"
	"testing"
)

func findConfigParam(t *testing.T, s *Server, name string) configParam {
	t.Helper()
	for _, p := range s.configParams() {
		if p.name == name {
			return p
		}
	}
	t.Fatalf("config param %q not found", name)
	return configParam{}
}

// TestRequestCapsRequirePersistenceControl covers the gate: an exposed,
// unauthenticated listener cannot clear or change its own request caps, while a
// loopback or authenticated listener still can (including 0 = unlimited).
func TestRequestCapsRequirePersistenceControl(t *testing.T) {
	caps := []string{"max_command_bytes", "max_image_pixels", "max_images", "max_texts", "max_pairs"}

	exposed := &Server{addr: ":6379"}
	exposed.password.Store("")
	for _, name := range caps {
		p := findConfigParam(t, exposed, name)
		err := p.set(exposed, "7")
		if err == nil || !strings.Contains(err.Error(), "password") || !strings.Contains(err.Error(), "loopback") {
			t.Fatalf("CONFIG SET %s on exposed listener error = %v, want a password/loopback error", name, err)
		}
		if got := p.get(exposed); got != "0" {
			t.Fatalf("%s changed to %q after a refused CONFIG SET", name, got)
		}
	}

	loopback := &Server{addr: "127.0.0.1:6379"}
	loopback.password.Store("")
	authenticated := &Server{addr: ":6379"}
	authenticated.password.Store("hunter2")
	for _, s := range []*Server{loopback, authenticated} {
		for _, name := range caps {
			p := findConfigParam(t, s, name)
			if err := p.set(s, "7"); err != nil {
				t.Fatalf("CONFIG SET %s on allowed listener = %v", name, err)
			}
			if got := p.get(s); got != "7" {
				t.Fatalf("%s = %q after allowed CONFIG SET, want 7", name, got)
			}
			if err := p.set(s, "0"); err != nil {
				t.Fatalf("CONFIG SET %s 0 on allowed listener = %v", name, err)
			}
			if got := p.get(s); got != "0" {
				t.Fatalf("%s = %q, want 0 = unlimited", name, got)
			}
		}
	}
}
