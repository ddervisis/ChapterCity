package web

import (
	"testing"

	entindexer "github.com/ddervisis/ChapterCity/internal/ent/indexer"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

func TestSplitIndexersByYAMLDefSurfacesLegacyDuplicates(t *testing.T) {
	t.Parallel()

	rows := []view.IndexerRowView{
		{ID: "1", Name: "test", Kind: string(entindexer.KindDirectYaml), DefinitionID: "sample-scans"},
		{ID: "2", Name: "Sample Scans", Kind: string(entindexer.KindDirectYaml), DefinitionID: "sample-scans"},
		{ID: "3", Name: "Sample Torznab", Kind: string(entindexer.KindTorznab)},
	}
	defNames := map[string]string{
		"sample-scans": "Sample Scans",
	}

	configured, byDef := splitIndexersByYAMLDef(rows, defNames)
	linked := byDef["sample-scans"]
	if linked == nil || linked.ID != "2" || linked.Name != "Sample Scans" {
		t.Fatalf("YAML card linked indexer = %+v, want canonical Sample Scans (ID=2)", linked)
	}
	if len(configured) != 2 {
		t.Fatalf("configured indexers len = %d, want 2 (legacy duplicate + torznab): %+v", len(configured), configured)
	}
	if configured[0].ID != "1" || configured[0].Name != "test" {
		t.Fatalf("expected legacy duplicate \"test\" surfaced in Configured Indexers, got %+v", configured[0])
	}
	if configured[1].ID != "3" {
		t.Fatalf("expected torznab in Configured Indexers, got %+v", configured[1])
	}
}
