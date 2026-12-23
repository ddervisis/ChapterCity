//go:build ignore

package main

import (
	"log"

	"entgo.io/ent/entc"
	"entgo.io/ent/entc/gen"
)

func main() {
	cfg := &gen.Config{
		Target:  "../internal/ent",
		Package: "github.com/ddervisis/ChapterCity/internal/ent",
	}

	opts := []entc.Option{
		entc.FeatureNames(
			"sql/upsert",
			"sql/modifier",
			"sql/lock",
			"sql/versioned-migration",
		),
	}

	if err := entc.Generate("./schema", cfg, opts...); err != nil {
		log.Fatalf("running ent codegen: %v", err)
	}
}
