//go:build !unix

package main

import (
	"errors"
	"os"
)

func execLogged(*os.File, string, []string) error { return errors.New("only supported on Linux") }
