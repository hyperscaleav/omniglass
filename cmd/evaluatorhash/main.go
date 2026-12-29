// Command evaluatorhash prints the hash of the evaluator's source in the tree
// it runs in (evalhash.Hash, the same hash the bench records with each run).
// Every build stamps it into the server binary (#3620):
//
//	go build -ldflags "-X github.com/hyperscaleav/omniglass/internal/capacity.evaluatorHash=$(go run ./cmd/evaluatorhash)" ./cmd/omniglass
//
// so the capacity gate can tell whether the cost model was measured on the
// evaluation code the server runs. It reads files only, so it is cheap. Run it
// at the repository root; it fails, and prints nothing, when it finds no
// evaluator source there.
package main

import (
	"fmt"
	"io"
	"log"
	"os"

	"github.com/hyperscaleav/omniglass/internal/evalhash"
)

func main() {
	if err := run(os.Stdout, "."); err != nil {
		log.Fatalf("evaluatorhash: %v", err)
	}
}

// run writes the hash of the evaluator's source under root, then a newline.
func run(w io.Writer, root string) error {
	h, _, err := evalhash.Hash(root)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, h)
	return err
}
