package schema

import (
	"strings"
	"testing"
)

func TestCatalogCounts117Methods(t *testing.T) {
	core, err := CoreMethodNames()
	if err != nil {
		t.Fatalf("CoreMethodNames: %v", err)
	}
	if len(core) != 84 {
		t.Fatalf("expected 84 core methods, got %d", len(core))
	}
	all, err := AllMethodNames()
	if err != nil {
		t.Fatalf("AllMethodNames: %v", err)
	}
	if len(all) != 138 {
		t.Fatalf("expected 138 total methods (84 core + 54 block), got %d", len(all))
	}
	crs, err := Creators()
	if err != nil {
		t.Fatalf("Creators: %v", err)
	}
	if len(crs) != 6 {
		t.Fatalf("expected 6 creators, got %d", len(crs))
	}
	// Verify all 117 methods appear in /llms.txt and /llms.html.
	txt := RenderLLMSTxt()
	html := RenderLLMSHTML()
	for _, m := range all {
		if !strings.Contains(txt, m) {
			t.Errorf("/llms.txt missing method %s", m)
		}
		if !strings.Contains(html, m) {
			t.Errorf("/llms.html missing method %s", m)
		}
	}
}

func TestRuntimeSchemaRulesC17C18(t *testing.T) {
	// C18: session.create accepts extra top-level property despite additionalProperties:false.
	if err := ValidateInput("session.create", []byte(`{"label":"ok","bogus":123}`)); err != nil {
		t.Fatalf("C18 violated: session.create rejected extra top-level property: %v", err)
	}
	// C5: session.new_window requires layout at runtime.
	err := ValidateInput("session.new_window", []byte(`{"session_id":"session:1"}`))
	if err == nil || !strings.Contains(err.Error(), "layout is required") {
		t.Fatalf("C5 violated: expected layout required error, got %v", err)
	}
	// C17: session.new_layer requires bounds and layout at runtime.
	err = ValidateInput("session.new_layer", []byte(`{"session_id":"session:1"}`))
	if err == nil || !strings.Contains(err.Error(), `"bounds"`) {
		t.Fatalf("C17 violated: expected missing bounds error, got %v", err)
	}
	// Nested additionalProperties:false IS enforced.
	err = ValidateInput("session.create", []byte(`{"initial_windows":[{"bogus_nested":1}]}`))
	if err == nil {
		t.Fatalf("expected nested additional property rejection")
	}
}
