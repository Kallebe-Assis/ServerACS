// Package buildinfo guarda a versão gravada no binário na hora do build (-ldflags -X).
package buildinfo

var (
	Version   = "dev"
	Commit    = ""
	BuildDate = ""
)
