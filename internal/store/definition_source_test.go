package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/polds/factory/internal/store"
)

func TestDefinitionSourceFixedAtCreate(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	first := validDefinition()
	first.Digest = "digest-a"
	first.FilesJSON = json.RawMessage(`[{"path":"factory.yaml","content":"name: acme\n"}]`)
	first.DefaultSource = &store.DefinitionSource{
		Kind: store.SourceGit, GitURL: "https://process.example/default.git", GitRef: "main",
	}
	if _, err := h.st.ApplyDefinition(ctx, "acme", first); err != nil {
		t.Fatal(err)
	}
	snap, err := h.st.ReadAppliedSnapshot(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Source.GitURL != "https://process.example/default.git" || snap.Digest != "digest-a" {
		t.Fatalf("snapshot %+v", snap.Source)
	}

	again := validDefinition()
	again.Digest = "digest-a"
	again.FilesJSON = first.FilesJSON
	again.DefaultSource = &store.DefinitionSource{
		Kind: store.SourceGit, GitURL: "https://process.example/changed.git", GitRef: "main",
	}
	if _, err := h.st.ApplyDefinition(ctx, "acme", again); err != nil {
		t.Fatal(err)
	}
	snap, err = h.st.ReadAppliedSnapshot(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Source.GitURL != "https://process.example/default.git" {
		t.Fatalf("process default replaced the stored source: %s", snap.Source.GitURL)
	}

	other := validDefinition()
	other.Digest = "digest-b"
	other.FilesJSON = first.FilesJSON
	other.Source = &store.DefinitionSource{
		Kind: store.SourceGit, GitURL: "https://other.example/factory.git", GitRef: "main",
	}
	if _, err := h.st.ApplyDefinition(ctx, "acme", other); !errors.Is(err, store.ErrSecondSource) {
		t.Fatalf("second source err %v", err)
	}
	snap, err = h.st.ReadAppliedSnapshot(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Digest != "digest-a" || snap.Source.GitURL != "https://process.example/default.git" {
		t.Fatalf("second source wrote %+v %s", snap.Source, snap.Digest)
	}

	rows, err := h.st.ListGitSources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Name != "acme" || rows[0].Source.GitURL != "https://process.example/default.git" {
		t.Fatalf("sources %+v", rows)
	}
}

func TestStaleGenerationWritesNothing(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	def := validDefinition()
	def.Generation = 2
	def.CheckGeneration = true
	def.Digest = "one"
	def.FilesJSON = json.RawMessage(`[{"path":"factory.yaml","content":"name: acme\n"}]`)
	def.DefaultSource = &store.DefinitionSource{Kind: store.SourceAPI}
	if _, err := h.st.ApplyDefinition(ctx, "acme", def); err != nil {
		t.Fatal(err)
	}
	def.Generation = 2
	def.Digest = "two"
	err := func() error {
		_, err := h.st.ApplyDefinition(ctx, "acme", def)
		return err
	}()
	var stale *store.StaleGenerationError
	if !errors.As(err, &stale) || stale.Current != 2 {
		t.Fatalf("stale %v", err)
	}
	snap, err := h.st.ReadAppliedSnapshot(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Digest != "one" || snap.Generation != 2 {
		t.Fatalf("stale write %+v", snap)
	}
}
