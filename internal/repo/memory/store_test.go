package memory_test

import (
	"testing"

	"github.com/dekhovalyg/veridex/internal/repo"
	"github.com/dekhovalyg/veridex/internal/repo/memory"
	"github.com/dekhovalyg/veridex/internal/repo/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) repo.ChainStore { return memory.New() })
}
