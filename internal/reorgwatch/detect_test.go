package reorgwatch

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"
)

func mkChain(start, n uint64, forkTag string) []Block {
	out := make([]Block, n)
	for i := uint64(0); i < n; i++ {
		num := start + i
		parent := fmt.Sprintf("0x%s_%d", forkTag, num-1)
		if num == 0 {
			parent = "0x0"
		} else if i == 0 {
			parent = fmt.Sprintf("0xmain_%d", num-1)
		}
		out[i] = Block{
			Number: num,
			Hash:   fmt.Sprintf("0x%s_%d", forkTag, num),
			Parent: parent,
		}
	}
	return out
}

func TestApply_SameAndExtend(t *testing.T) {
	chain := mkChain(10, 5, "main") // 10..14

	// Повтор или отставание внутри известной цепочки
	res, err := Apply(chain, []Block{chain[2]}, 10)
	require.NoError(t, err)
	require.Equal(t, KindSame, res.Kind)
	require.Equal(t, chain, res.Chain)

	// Расширение вперёд без отката
	b15 := Block{Number: 15, Hash: "0xmain_15", Parent: chain[4].Hash}
	res, err = Apply(chain, []Block{b15}, 4)
	require.NoError(t, err)
	require.Equal(t, KindExtended, res.Kind)
	require.Len(t, res.Chain, 4)
	require.Equal(t, uint64(15), res.Chain[len(res.Chain)-1].Number)
}

func TestApply_Reorg(t *testing.T) {
	chain := mkChain(10, 6, "main") // 10..15
	// Реорг глубины 2: LCA = 13, сняты 14 и 15, новая ветка 14'..16'
	b14 := Block{Number: 14, Hash: "0xfork_14", Parent: chain[3].Hash}
	b15 := Block{Number: 15, Hash: "0xfork_15", Parent: b14.Hash}
	b16 := Block{Number: 16, Hash: "0xfork_16", Parent: b15.Hash}

	// Сначала даём только голову 16' - должен попросить родителя 15'
	res, err := Apply(chain, []Block{b16}, 10)
	require.NoError(t, err)
	require.Equal(t, KindNeedParent, res.Kind)
	require.Equal(t, b15.Hash, res.NeedHash)
	require.Equal(t, uint64(15), res.NeedNumber)

	// С полной веткой [14', 15', 16'] находит LCA = 13 и глубину 2
	res, err = Apply(chain, []Block{b14, b15, b16}, 10)
	require.NoError(t, err)
	require.Equal(t, KindReorg, res.Kind)
	require.NotNil(t, res.Reorg)
	require.Equal(t, uint64(13), res.Reorg.LCA.Number)
	require.Equal(t, uint64(2), res.Reorg.Depth)
	require.Equal(t, []string{chain[4].Hash, chain[5].Hash}, res.Reorg.Orphaned)
	require.Equal(t, uint64(16), res.Chain[len(res.Chain)-1].Number)
}

func TestApply_Unresolved(t *testing.T) {
	chain := mkChain(10, 3, "main") // 10..12
	b9 := Block{Number: 9, Hash: "0xold_9", Parent: "0xold_8"}
	res, err := Apply(chain, []Block{b9}, 10)
	require.NoError(t, err)
	require.Equal(t, KindUnresolved, res.Kind)
}

func TestApply_Property(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		chainLen := rapid.IntRange(2, 20).Draw(t, "chainLen")
		start := uint64(100)
		chain := mkChain(start, uint64(chainLen), "m")

		forkOffset := rapid.IntRange(0, chainLen-1).Draw(t, "forkOffset")
		branchLen := rapid.IntRange(1, 5).Draw(t, "branchLen")
		tag := rapid.StringMatching(`[a-z]{3}`).Draw(t, "tag")

		branch := make([]Block, branchLen)
		parentHash := chain[forkOffset].Hash
		for i := 0; i < branchLen; i++ {
			num := chain[forkOffset].Number + uint64(i) + 1
			h := fmt.Sprintf("0x%s_%d_%d", tag, forkOffset, i)
			branch[i] = Block{Number: num, Hash: h, Parent: parentHash}
			parentHash = h
		}

		res, err := Apply(chain, branch, 50)
		require.NoError(t, err)

		// Итоговая цепочка всегда связна
		for i := 1; i < len(res.Chain); i++ {
			require.Equal(t, res.Chain[i-1].Number+1, res.Chain[i].Number)
			require.Equal(t, res.Chain[i-1].Hash, res.Chain[i].Parent)
		}

		if forkOffset == chainLen-1 {
			require.Equal(t, KindExtended, res.Kind)
			require.Nil(t, res.Reorg)
		} else {
			require.Equal(t, KindReorg, res.Kind)
			require.NotNil(t, res.Reorg)
			wantDepth := uint64(chainLen - 1 - forkOffset)
			require.Equal(t, wantDepth, res.Reorg.Depth)
			require.Len(t, res.Reorg.Orphaned, int(wantDepth))
		}
	})
}

func TestParseChainPolls(t *testing.T) {
	got, err := ParseChainPolls([]string{"eth:5s", "polygon:1500ms", "bsc:1s"})
	require.NoError(t, err)
	require.Equal(t, 5*time.Second, got["eth"])
	require.Equal(t, 1500*time.Millisecond, got["polygon"])
	require.Equal(t, time.Second, got["bsc"])

	_, err = ParseChainPolls([]string{"polygon"})
	require.Error(t, err)
	_, err = ParseChainPolls([]string{"polygon:0s"})
	require.Error(t, err)
	_, err = ParseChainPolls([]string{"polygon:abc"})
	require.Error(t, err)
}
