// Package analyze считает оценки RQ3 по журналу наблюдателя: p̂_k, границы
// Клоппера–Пирсона, правило трёх и k̂(ε) (docs/03-formal-model.md §4).
// Только чистые функции: чтение БД и печать — снаружи
package analyze

import (
	"math"
)

// lbeta - логарифм бета-функции
func lbeta(a, b float64) float64 {
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	return la + lb - lab
}

// BetaInc - регуляризованная неполная бета-функция I_x(a, b), непрерывная
// дробь по методу Лентца (Numerical Recipes, betacf)
func BetaInc(x, a, b float64) float64 {
	switch {
	case x <= 0:
		return 0
	case x >= 1:
		return 1
	}
	front := math.Exp(a*math.Log(x) + b*math.Log1p(-x) - lbeta(a, b))
	// сходимость быстрее при x < (a+1)/(a+b+2); иначе по симметрии
	if x < (a+1)/(a+b+2) {
		return front * betacf(x, a, b) / a
	}
	return 1 - front*betacf(1-x, b, a)/b
}

func betacf(x, a, b float64) float64 {
	const (
		maxIter = 500
		eps     = 1e-15
		tiny    = 1e-300
	)
	qab, qap, qam := a+b, a+1, a-1
	c := 1.0
	d := 1 - qab*x/qap
	if math.Abs(d) < tiny {
		d = tiny
	}
	d = 1 / d
	h := d
	for m := 1; m <= maxIter; m++ {
		fm := float64(m)
		m2 := 2 * fm
		aa := fm * (b - fm) * x / ((qam + m2) * (a + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		h *= d * c
		aa = -(a + fm) * (qab + fm) * x / ((a + m2) * (qap + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		del := d * c
		h *= del
		if math.Abs(del-1) < eps {
			break
		}
	}
	return h
}

// BetaQuantile - x, при котором I_x(a, b) = p. Бисекция: функция монотонна,
// 200 шагов дают точность до машинной
func BetaQuantile(p, a, b float64) float64 {
	lo, hi := 0.0, 1.0
	for i := 0; i < 200; i++ {
		mid := (lo + hi) / 2
		if BetaInc(mid, a, b) < p {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}

// UpperBound - односторонняя верхняя граница Клоппера–Пирсона уровня 1−alpha
// для доли при m успехах из n: p, при котором P(X ≤ m | p) = alpha.
// При m = 0 равна 1 − alpha^(1/n) ≈ 3/n при alpha = 0,05 (правило трёх)
func UpperBound(m, n uint64, alpha float64) float64 {
	switch {
	case n == 0 || m >= n:
		return 1
	case m == 0:
		return 1 - math.Pow(alpha, 1/float64(n))
	}
	return BetaQuantile(1-alpha, float64(m)+1, float64(n-m))
}

// LowerBound - нижняя граница Клоппера–Пирсона: p, при котором
// P(X ≥ m | p) = alpha. Для двустороннего интервала уровня 1−α передавайте α/2
func LowerBound(m, n uint64, alpha float64) float64 {
	switch {
	case n == 0 || m == 0:
		return 0
	case m == n:
		return math.Pow(alpha, 1/float64(n))
	}
	return BetaQuantile(alpha, float64(m), float64(n-m)+1)
}

// RuleOfThree - 3/n: приближённая верхняя граница 95 % при m = 0
func RuleOfThree(n uint64) float64 {
	if n == 0 {
		return 1
	}
	return 3 / float64(n)
}
