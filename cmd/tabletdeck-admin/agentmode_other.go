//go:build !windows && !darwin

package main

import "errors"

// On Linux the app runs only as the hub; the agent is set up with systemd (scripts/linux).
var canAgent = false

func agentInstalled() bool    { return false }
func agentPlistCurrent() bool { return false }
func startAgent() string      { return "Agent mode isn't in the app on this system yet" }
func stopAgent()              {}
func removeAgent()            {}
func removeHub()              {}
func runCLI(...string) (string, error) {
	return "", errors.New("agent mode isn't in the app on this system yet")
}
