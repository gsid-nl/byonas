package main

import "errors"

// restart: run in a console, the agent ends after an update; the service
// is started again by the service manager (see service_windows.go).
func restart() error {
	return errors.New("the new version of the agent is in place: start byonas-agent again")
}
