//go:build e2e

package e2e

import "testing"

func TestInstall(t *testing.T) {}

func TestOne(t *testing.T) {}

// Not tests: the main function of the tests, a helper with another signature, a name that only begins with Test, and a
// method.
func TestMain(m *testing.M) {}

func TestHelper(t *testing.T, name string) {}

func Testify(t *testing.T) {}

type suite struct{}

func (suite) TestMethod(t *testing.T) {}

func TestResult(t *testing.T) error { return nil }

func TestValue(t testing.T) {}

func TestPointer(t *int) {}

func TestNoParams() {}
