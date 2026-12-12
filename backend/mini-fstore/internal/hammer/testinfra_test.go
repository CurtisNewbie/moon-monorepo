package hammer

import (
	"os"
	"testing"
)

// skipUnlessIT skips tests that need infrastructure this package cannot start
// on its own. Run them with MINI_FSTORE_IT=1.
func skipUnlessIT(t *testing.T, needs string) {
	t.Helper()
	if os.Getenv("MINI_FSTORE_IT") != "1" {
		t.Skipf("needs %s; set MINI_FSTORE_IT=1 to run", needs)
	}
}
