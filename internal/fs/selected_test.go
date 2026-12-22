package fs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/rvabraham/portal/internal/brand"
	"github.com/rvabraham/portal/internal/server"
)

func TestFSSelectedMethod(t *testing.T) {
	dir := t.TempDir()
	csvPath := filepath.Join(dir, "a.csv")
	if err := os.WriteFile(csvPath, []byte("x,y\n1,2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "b-link.csv")
	_ = os.Symlink(csvPath, linkPath)

	cr := NewCreator()

	// Non-browser flavor must answer not_supported.
	fsBlk, err := cr.Create(brand.FlavorFS, json.RawMessage(`{"working_dir":"`+dir+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = fsBlk.Start(context.Background(), "block:fs1")
	defer fsBlk.Close("request")
	_, err = fsBlk.Method(context.Background(), "selected", nil)
	var apiErr *server.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "not_supported" {
		t.Fatalf("expected not_supported on fs flavor, got %v", err)
	}

	// Browser flavor returns selected entry with kind, name, path, mime, size, modified_at.
	brBlk, err := cr.Create(brand.FlavorFSBrowser, json.RawMessage(`{"working_dir":"`+dir+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := brBlk.Start(context.Background(), "block:br1"); err != nil {
		t.Fatal(err)
	}
	defer brBlk.Close("request")

	res, err := brBlk.Method(context.Background(), "selected", nil)
	if err != nil {
		t.Fatalf("selected: %v", err)
	}
	raw, _ := json.Marshal(res)
	var out struct {
		Items []struct {
			Kind       string `json:"kind"`
			Name       string `json:"name"`
			Path       string `json:"path"`
			MIME       string `json:"mime"`
			Size       *int64 `json:"size"`
			ModifiedAt string `json:"modified_at"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 {
		t.Fatalf("expected 1 selected item, got %s", raw)
	}
	it := out.Items[0]
	if it.Kind != "file" || it.Name != "a.csv" || it.Path != csvPath || it.MIME != "text/csv" || it.Size == nil || *it.Size != 8 || it.ModifiedAt == "" {
		t.Fatalf("unexpected selected item: %+v", it)
	}
}
