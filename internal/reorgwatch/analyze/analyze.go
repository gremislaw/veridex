package analyze

import (
	"fmt"
	"io"
	"sort"
	"text/tabwriter"
)

// Event - реорганизация, замеченная одним провайдером
type Event struct {
	Chain, Provider, LCAHash string
	Depth                    uint64
}

// Interval - интервал наблюдения провайдера в номерах блоков [Start, Stop)
type Interval struct {
	Chain, Provider string
	Start, Stop     uint64
}

// Params - параметры анализа
type Params struct {
	// Alpha - уровень значимости границ (1−Alpha - доверительный уровень)
	Alpha float64
	// Epsilons - допустимые риски для k̂(ε)
	Epsilons []float64
	// MinProviders - сколько провайдеров должно подтвердить событие и покрывать
	// блок, чтобы учесть их: отсекает артефакты балансировщика одного провайдера
	MinProviders int
}

// Row - оценка для одной глубины k
type Row struct {
	K           uint64
	M           uint64
	PHat        float64
	Lower       float64 // двусторонняя граница КП уровня 1−Alpha
	Upper       float64 // односторонняя верхняя граница КП уровня 1−Alpha
	RuleOfThree float64 // 3/N, только если M = 0
}

// KHat - результат k̂(ε)
type KHat struct {
	Epsilon float64
	K       uint64
	// OK = false: при данном N даже m_k = 0 не даёт верхней границы ≤ ε
	OK bool
}

// ChainReport - результат по одной сети
type ChainReport struct {
	Chain  string
	N      uint64 // блоков, покрытых ≥ MinProviders провайдерами
	Events int    // сгруппированных событий, подтверждённых ≥ MinProviders
	Rows   []Row
	KHats  []KHat
}

// Confirmed группирует события по (сеть, LCA): одна реорганизация, замеченная
// несколькими провайдерами, - одно событие. Глубина - наибольшая из замеченных
// (провайдер с редким опросом мог пропустить промежуточные головы).
// Возвращает глубины по сетям
func Confirmed(events []Event, minProviders int) map[string][]uint64 {
	type key struct{ chain, lca string }
	type agg struct {
		depth     uint64
		providers map[string]bool
	}
	groups := map[key]*agg{}
	for _, e := range events {
		k := key{e.Chain, e.LCAHash}
		g := groups[k]
		if g == nil {
			g = &agg{providers: map[string]bool{}}
			groups[k] = g
		}
		g.providers[e.Provider] = true
		if e.Depth > g.depth {
			g.depth = e.Depth
		}
	}
	out := map[string][]uint64{}
	for k, g := range groups {
		if len(g.providers) >= minProviders {
			out[k.chain] = append(out[k.chain], g.depth)
		}
	}
	return out
}

// Coverage - число блоков [Start, Stop), покрытых не менее q интервалами
// разных провайдеров. Интервалы одного провайдера не пересекаются по построению
func Coverage(ivs []Interval, q int) uint64 {
	type point struct {
		at    uint64
		delta int
	}
	pts := make([]point, 0, 2*len(ivs))
	for _, iv := range ivs {
		if iv.Stop > iv.Start {
			pts = append(pts, point{iv.Start, 1}, point{iv.Stop, -1})
		}
	}
	sort.Slice(pts, func(i, j int) bool {
		if pts[i].at != pts[j].at {
			return pts[i].at < pts[j].at
		}
		return pts[i].delta < pts[j].delta // закрытия раньше открытий
	})
	var total, last uint64
	cnt := 0
	for _, p := range pts {
		if cnt >= q {
			total += p.at - last
		}
		cnt += p.delta
		last = p.at
	}
	return total
}

// Analyze строит отчёты по сетям (в порядке имён)
func Analyze(events []Event, ivs []Interval, p Params) []ChainReport {
	if p.MinProviders < 1 {
		p.MinProviders = 1
	}
	depths := Confirmed(events, p.MinProviders)
	byChain := map[string][]Interval{}
	for _, iv := range ivs {
		byChain[iv.Chain] = append(byChain[iv.Chain], iv)
	}
	for c := range depths {
		if _, ok := byChain[c]; !ok {
			byChain[c] = nil
		}
	}
	chains := make([]string, 0, len(byChain))
	for c := range byChain {
		chains = append(chains, c)
	}
	sort.Strings(chains)

	var out []ChainReport
	for _, c := range chains {
		out = append(out, chainReport(c, depths[c], Coverage(byChain[c], p.MinProviders), p))
	}
	return out
}

func chainReport(chain string, depths []uint64, n uint64, p Params) ChainReport {
	var maxD uint64
	for _, d := range depths {
		if d > maxD {
			maxD = d
		}
	}
	rep := ChainReport{Chain: chain, N: n, Events: len(depths)}
	// строка maxD+1 с m = 0 - консервативная оценка для ненаблюдавшихся глубин
	for k := uint64(1); k <= maxD+1; k++ {
		var m uint64
		for _, d := range depths {
			if d >= k {
				m++
			}
		}
		r := Row{K: k, M: m, Upper: UpperBound(m, n, p.Alpha), Lower: LowerBound(m, n, p.Alpha/2)}
		if n > 0 {
			r.PHat = float64(m) / float64(n)
		}
		if m == 0 {
			r.RuleOfThree = RuleOfThree(n)
		}
		rep.Rows = append(rep.Rows, r)
	}
	for _, eps := range p.Epsilons {
		kh := KHat{Epsilon: eps}
		for _, r := range rep.Rows {
			if r.Upper <= eps {
				kh.K, kh.OK = r.K, true
				break
			}
		}
		rep.KHats = append(rep.KHats, kh)
	}
	return rep
}

// Print печатает отчёты таблицами
func Print(w io.Writer, reps []ChainReport, p Params) {
	for _, r := range reps {
		fmt.Fprintf(w, "\n== %s: N = %d блоков, событий = %d (alpha = %g, min провайдеров = %d)\n",
			r.Chain, r.N, r.Events, p.Alpha, p.MinProviders)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "k\tm_k\tp̂_k\tКП нижн. (2-стор.)\tКП верхн. (1-стор.)\t3/N")
		for _, row := range r.Rows {
			rot := "-"
			if row.M == 0 {
				rot = fmt.Sprintf("%.3e", row.RuleOfThree)
			}
			fmt.Fprintf(tw, "%d\t%d\t%.3e\t%.3e\t%.3e\t%s\n", row.K, row.M, row.PHat, row.Lower, row.Upper, rot)
		}
		tw.Flush()
		for _, kh := range r.KHats {
			if kh.OK {
				fmt.Fprintf(w, "k̂(ε=%g) = %d\n", kh.Epsilon, kh.K)
			} else {
				fmt.Fprintf(w, "k̂(ε=%g): не определена, N недостаточно (нужна верхняя граница ≤ ε при m_k = 0)\n", kh.Epsilon)
			}
		}
	}
}
