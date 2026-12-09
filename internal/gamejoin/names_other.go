//go:build !windows

package gamejoin

func readGameMemoryNames() memoryNameSnapshot {
	return memoryNameSnapshot{}
}
