package expression_test

import (
	"slices"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/expression"
)

// Fields that differ in name alone are listed once, under the word their
// struct's tag gives, so a list per protocol does not fill a page.
func TestFieldsThatAreAlikeAreListedOnce(t *testing.T) {
	type member struct {
		Down bool `expr:"down"`
	}
	type lists struct {
		A []member `expr:"network"`
		B []member `expr:"poe"`
	}
	type env struct {
		Upstream lists `expr:"upstream" alike:"carries" each:"what it says"`
	}
	var got []string
	for _, b := range expression.MustEnv[env](expression.Bool).Bindings() {
		got = append(got, b.Name)
	}
	if want := []string{"upstream.<carries>", "upstream.<carries>[].down"}; !slices.Equal(got, want) {
		t.Errorf("bindings = %v, want %v", got, want)
	}
}
