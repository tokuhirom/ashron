// Package project finds the directories that can hold configuration of the
// project.
package project

import (
	"os"
	"path/filepath"
)

// Dirs returns the working directory and its parents up to the root of the Git
// repository, nearest first. Outside a repository it is only the working
// directory.
func Dirs() []string {
	cwd, err := os.Getwd()
	if err != nil {
		return nil
	}
	var dirs []string
	for dir := cwd; ; dir = filepath.Dir(dir) {
		dirs = append(dirs, dir)
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dirs
		}
		if dir == filepath.Dir(dir) {
			return []string{cwd}
		}
	}
}

// ConfigDir returns the configuration directory of the user for ashron.
func ConfigDir() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "ashron")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.Getenv("HOME")
	}
	return filepath.Join(home, ".config", "ashron")
}
