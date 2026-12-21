//go:build !windows

// Package system lê informações do host (disco, memória) para a tela Sistema e o check-in da Central.
package system

import "syscall"

// Disk devolve total e livre (bytes) do sistema de arquivos que contém path.
func Disk(path string) (total, free uint64, err error) {
	var st syscall.Statfs_t
	if err = syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	return st.Blocks * uint64(st.Bsize), st.Bavail * uint64(st.Bsize), nil
}
