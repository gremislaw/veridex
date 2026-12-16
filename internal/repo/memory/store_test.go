package memory_test

import (
	"testing"

	"github.com/gremislaw/veridex/internal/repo"
	"github.com/gremislaw/veridex/internal/repo/memory"
	"github.com/gremislaw/veridex/internal/repo/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) repo.ChainStore { return memory.New() })
}
