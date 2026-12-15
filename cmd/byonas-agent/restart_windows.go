package main

import "errors"

// restart: the agent does not update itself on Windows yet.
func restart() error {
	return errors.New("the agent cannot restart itself on Windows")
}
