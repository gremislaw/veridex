package analyze

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStats_ClopperPearsonAndRuleOfThree(t *testing.T) {
	// Rule of three: 3/N
	require.InDelta(t, 0.003, RuleOfThree(1000), 1e-12)
	require.Equal(t, 1.0, RuleOfThree(0))

	// Для m = 0 односторонняя верхняя граница Клоппера–Пирсона равна 1 - alpha^(1/N)
	// при N = 1000, alpha = 0.05: 1 - 0.05^(1/1000) ≈ 0.0029912...
	wantZeroUpper := 1 - math.Pow(0.05, 1.0/1000.0)
	gotZeroUpper := UpperBound(0, 1000, 0.05)
	require.InDelta(t, wantZeroUpper, gotZeroUpper, 1e-6)
	require.Equal(t, 0.0, LowerBound(0, 1000, 0.025))

	// m = 5, N = 1000: нижняя < p̂=0.005 < верхняя
	lo := LowerBound(5, 1000, 0.025)
	hi := UpperBound(5, 1000, 0.05)
	require.Less(t, lo, 0.005)
	require.Greater(t, hi, 0.005)
	// При m = N верхняя = 1
	require.Equal(t, 1.0, UpperBound(10, 10, 0.05))
}

func TestCoverageAndConfirmed(t *testing.T) {
	ivs := []Interval{
		{Chain: "eth", Provider: "p1", Start: 100, Stop: 200},
		{Chain: "eth", Provider: "p2", Start: 150, Stop: 250},
	}
	// Покрытие ≥ 1 провайдером: [100, 250) = 150
	require.Equal(t, uint64(150), Coverage(ivs, 1))
	// Покрытие ≥ 2 провайдерами: [150, 200) = 50
	require.Equal(t, uint64(50), Coverage(ivs, 2))

	events := []Event{
		{Chain: "eth", Provider: "p1", LCAHash: "0x1", Depth: 1},
		{Chain: "eth", Provider: "p2", LCAHash: "0x1", Depth: 2},
		{Chain: "eth", Provider: "p1", LCAHash: "0x2", Depth: 1}, // только у p1
	}
	c1 := Confirmed(events, 1)
	require.Len(t, c1["eth"], 2)
	c2 := Confirmed(events, 2)
	require.Equal(t, []uint64{2}, c2["eth"])
}

func TestAnalyze_KHat(t *testing.T) {
	events := []Event{
		{Chain: "eth", Provider: "p1", LCAHash: "0x1", Depth: 1},
	}
	ivs := []Interval{
		{Chain: "eth", Provider: "p1", Start: 0, Stop: 10000},
	}
	reps := Analyze(events, ivs, Params{
		Alpha:        0.05,
		Epsilons:     []float64{1e-3, 1e-5},
		MinProviders: 1,
	})
	require.Len(t, reps, 1)
	r := reps[0]
	require.Equal(t, uint64(10000), r.N)
	require.Equal(t, 1, r.Events)
	// k=1: m=1, p̂=1e-4, верхняя граница ~ 4.7e-4 ≤ 1e-3 -> k̂(1e-3) = 1
	require.True(t, r.KHats[0].OK)
	require.Equal(t, uint64(1), r.KHats[0].K)
	// Для 1e-5 N=10000 недостаточно (3/10000 = 3e-4 > 1e-5)
	require.False(t, r.KHats[1].OK)
}
