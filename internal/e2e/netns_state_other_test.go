//go:build !(linux && netadmin)

package e2e

func checkNamespaceClean() int { return 0 }
