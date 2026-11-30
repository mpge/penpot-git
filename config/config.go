// Package config reads settings from the environment.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Get returns a variable, or fallback when it is empty.
func Get(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

// Bool reads true or false.
func Bool(name string) (bool, error) {
	v := Get(name, "false")
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", name)
	}
	return b, nil
}

// Int reads a whole number that is at least min.
func Int(name string, fallback, min int) (int, error) {
	n, err := strconv.Atoi(Get(name, strconv.Itoa(fallback)))
	if err != nil || n < min {
		return 0, fmt.Errorf("%s must be a number of at least %d", name, min)
	}
	return n, nil
}

// Secret reads the file named by NAME_FILE. Secrets are only read from files,
// so they do not show up in process listings or container metadata.
func Secret(name string) (string, error) {
	path := Get(name+"_FILE", "")
	if path == "" {
		if Get(name, "") != "" {
			return "", fmt.Errorf("put %s in a file and set %s_FILE to its path", name, name)
		}
		return "", nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%s_FILE: %w", name, err)
	}
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", fmt.Errorf("%s_FILE is empty", name)
	}
	return value, nil
}

// RequiredSecret is Secret, but the value must be set.
func RequiredSecret(name string) (string, error) {
	v, err := Secret(name)
	if err == nil && v == "" {
		err = fmt.Errorf("set %s_FILE", name)
	}
	return v, err
}

// Required reads a variable that must be set.
func Required(name string) (string, error) {
	v := Get(name, "")
	if v == "" {
		return "", fmt.Errorf("set %s", name)
	}
	return v, nil
}
