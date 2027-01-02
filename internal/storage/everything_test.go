package storage_test

import "github.com/hyperscaleav/omniglass/internal/scope"

// everything is the scope that reaches every row, for a test that is not about
// who may write.
var everything = scope.Set{All: true}
