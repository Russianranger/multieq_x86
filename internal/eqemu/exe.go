package eqemu

import "runtime"

// Exe is a server program's file name on this system.
func Exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// DatabasePrograms are the database's own programs that keep running.
var DatabasePrograms = []string{Exe("mariadbd"), Exe("mysqld")}
