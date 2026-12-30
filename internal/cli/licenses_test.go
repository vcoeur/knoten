package cli

import (
	"os"
	"testing"
)

const noLicensesVariable = "KNOTEN_CLI_TEST_NO_LICENSES"

// The tests run in builds with and without the real text.
func init() {
	licensesText = func() (string, bool) { return "The licenses of knoten\n", os.Getenv(noLicensesVariable) == "" }
}

func TestLicensesOfABuildWithoutThem(t *testing.T) {
	newHome(t).with(noLicensesVariable+"=1").requireFailure("system", "licenses")
}
