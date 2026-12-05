//go:build !unix

package containerowner

// processAlive cannot probe another process portably here, so it reports
// every owner alive: the sweep then removes nothing, which is the safe side.
func processAlive(int) bool { return true }

func pidNamespace() string { return "0" }
