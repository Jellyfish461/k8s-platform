package convergence

import (
	"os"
	"testing"

	"k8s-platform/internal/testsupport"
)

func TestMain(m *testing.M) {
	os.Exit(testsupport.Main(m))
}
