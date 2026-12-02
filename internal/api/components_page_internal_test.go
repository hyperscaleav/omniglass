package api

import (
	"errors"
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
		case "page_token":
			offset = true
		}
	}
	if !limit || !offset {
		t.Fatalf("GET /components must declare limit and page_token, got limit=%v page_token=%v", limit, offset)
	}
}

func TestPageAfter(t *testing.T) {
	t.Parallel()
	rows := []string{"a", "b", "c", "d", "e"}
	id := func(s string) string { return s }

	page, next, err := pageAfter(rows, id, "", 2)
	if err != nil || fmt.Sprint(page) != "[a b]" || next == "" {
		t.Fatalf("first page = %v, %q, %v; want [a b] and a token", page, next, err)
	}
	page, next, err = pageAfter(rows, id, next, 2)
	if err != nil || fmt.Sprint(page) != "[c d]" || next == "" {
		t.Fatalf("second page = %v, %q, %v; want [c d] and a token", page, next, err)
	}
	page, next, err = pageAfter(rows, id, next, 2)
	if err != nil || fmt.Sprint(page) != "[e]" || next != "" {
		t.Fatalf("last page = %v, %q, %v; want [e] and no token", page, next, err)
	}

	// A row created before the cursor between two reads does not repeat the
	// boundary row: the token names the last row seen, not a position.
	_, tok, _ := pageAfter(rows, id, "", 2)
	grown := []string{"0", "a", "b", "c", "d", "e"}
	page, _, err = pageAfter(grown, id, tok, 2)
	if err != nil || fmt.Sprint(page) != "[c d]" {
		t.Fatalf("after an insert before the cursor = %v, %v; want [c d]", page, err)
	}

	// The row the token names is gone, or the token is not ours.
	if _, _, err = pageAfter([]string{"a", "c"}, id, tok, 2); !errors.Is(err, errStalePageToken) {
		t.Fatalf("a token for a removed row = %v; want errStalePageToken", err)
	}
	if _, _, err = pageAfter(rows, id, "!!not-base64", 2); !errors.Is(err, errStalePageToken) {
		t.Fatalf("a malformed token = %v; want errStalePageToken", err)
	}
	if page, next, err = pageAfter(nil, id, "", 5); err != nil || len(page) != 0 || next != "" {
		t.Fatalf("empty list = %v, %q, %v", page, next, err)
	}
}
