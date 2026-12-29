package main

import (
	"fmt"
	"strconv"
	"strings"
)

// unwatched are the packages the race detector leaves out: SQLite itself and
// the C library it runs on, both translated from C, which take most of the
// time of a run with race. The driver between them and the program stays
// watched, so a buffer the program changes while a query reads it is still
// found; with all of modernc.org left out it is not. So these two and no more.
var unwatched = []string{"modernc.org/sqlite/lib", "modernc.org/libc"}

// scenariosAtOnce is how many scenarios of the integration layer run side by
// side. They mostly wait for processes, so there are more of them than
// processors, on every machine the same number.
const scenariosAtOnce = 12

// raceArgs are the arguments that make a go test one with race.
func raceArgs() []string {
	args := []string{"-race"}
	for _, pkg := range unwatched {
		args = append(args, "-gcflags="+pkg+"=-race=false")
	}
	return args
}

// integrationArgs are the arguments of the integration layer's go test.
func integrationArgs() []string {
	return []string{"-parallel=" + strconv.Itoa(scenariosAtOnce)}
}

// goArgs is the answer of gate goargs: the arguments the gate gives go test
// for a run, on one line, for the workflow that runs the same tests.
func goArgs(run string) (string, error) {
	switch run {
	case "race":
		return strings.Join(raceArgs(), " "), nil
	case "integration":
		return strings.Join(integrationArgs(), " "), nil
	}
	return "", fmt.Errorf("no run %q: race or integration", run)
}
