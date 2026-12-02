package api

import (
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// GET /components pages by default (#2942): the spec declares a limit default
// and an offset, so a caller that names neither gets a bounded page rather than
// the whole fleet.
func TestListComponentsDeclaresADefaultPage(t *testing.T) {
	t.Parallel()
	op := specAPI(storage.UnimplementedGateway{}).OpenAPI().Paths["/components"].Get
	if op == nil {
		t.Fatal("no GET /components operation")
	}
	var limit, offset bool
	for _, p := range op.Parameters {
		switch p.Name {
		case "limit":
			limit = true
			if got, want := fmt.Sprint(p.Schema.Default), fmt.Sprint(componentsDefaultPage); got != want {
				t.Errorf("limit default = %q, want %q", got, want)
			}
		case "offset":
			offset = true
		}
	}
	if !limit || !offset {
		t.Fatalf("GET /components must declare limit and offset, got limit=%v offset=%v", limit, offset)
	}
}

func TestPageWindow(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name             string
		n, offset, limit int
		wantFrom, wantTo int
	}{
		{"first page", 10, 0, 4, 0, 4},
		{"second page", 10, 4, 4, 4, 8},
		{"short last page", 10, 8, 4, 8, 10},
		{"offset past the end", 10, 12, 4, 10, 10},
		{"limit past the end", 3, 0, 1000, 0, 3},
		{"empty", 0, 0, 5, 0, 0},
	} {
		from, to := pageWindow(c.n, c.offset, c.limit)
		if from != c.wantFrom || to != c.wantTo {
			t.Errorf("%s: pageWindow(%d,%d,%d) = %d,%d; want %d,%d", c.name, c.n, c.offset, c.limit, from, to, c.wantFrom, c.wantTo)
		}
	}
}
