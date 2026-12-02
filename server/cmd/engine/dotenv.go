package main

import (
	"errors"
	"io/fs"

	"github.com/joho/godotenv"
)

// envFiles are tried in order, so the engine finds the repository's .env
// whether it runs from the repository root or from server/.
var envFiles = []string{".env", "../.env"}

// loadEnvFile reads the first .env file found into the environment.
// Variables already set (e.g. by Docker) win over the file.
func loadEnvFile() (string, error) {
	for _, f := range envFiles {
		err := godotenv.Load(f)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return f, err
		}
	}
	return "", nil
}
