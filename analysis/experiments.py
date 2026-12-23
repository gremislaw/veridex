#!/usr/bin/env python3
"""Воспроизводимые эксперименты для docs/03-formal-model.md.

Только стандартная библиотека Python 3: никаких внешних зависимостей,
детерминированный seed. Включает:
  1) Пуассон vs процесс Хоукса (MLE, LRT, компенсированные остатки Огаты, KS-тест);
  2) Идентифицируемость Dawid–Skene (EM) при n = 2 против n = 3;
  3) Сравнение static k, value-dependent k*(V) и адаптивного Online CRC при смене режима;
  4) Опциональный разбор реального среза событий reorgwatch (--events-csv).
"""

from __future__ import annotations

import argparse
import csv
import json
import math
import random
from pathlib import Path


# ---------- Вспомогательные функции ----------

def ks_exp1(deltas: list[float]) -> tuple[float, float]:
    """Критерий Колмогорова–Смирнова против Exp(1): возвращает (D, асимпт. p-value)."""
    n = len(deltas)
    if n == 0:
        return 1.0, 0.0
    xs = sorted(max(0.0, d) for d in deltas)
    d_stat = 0.0
    for i, x in enumerate(xs, start=1):
        f = 1.0 - math.exp(-x)
        d_stat = max(d_stat, abs(i / n - f), abs((i - 1) / n - f))
    # Асимптотика Колмогорова (приближение Смирнова)
    lam = (math.sqrt(n) + 0.12 + 0.11 / math.sqrt(n)) * d_stat
    p = 0.0
    for k in range(1, 50):
        term = 2.0 * ((-1) ** (k - 1)) * math.exp(-2.0 * (k * lam) ** 2)
        p += term
        if abs(term) < 1e-12:
            break
    return d_stat, min(1.0, max(0.0, p))


def nelder_mead(fn, x0: list[float], step: float = 0.25, max_iter: int = 350) -> tuple[list[float], float]:
    """Простая реализация Nelder–Mead для минимизации функции 3 переменных."""
    n = len(x0)
    simplex = [list(x0)]
    for i in range(n):
        v = list(x0)
        v[i] += step
        simplex.append(v)
    vals = [fn(v) for v in simplex]

    for _ in range(max_iter):
        order = sorted(range(n + 1), key=lambda i: vals[i])
        simplex = [simplex[i] for i in order]
        vals = [vals[i] for i in order]
        if abs(vals[-1] - vals[0]) < 1e-9:
            break
        centroid = [sum(simplex[i][j] for i in range(n)) / n for j in range(n)]
        xr = [centroid[j] + 1.0 * (centroid[j] - simplex[-1][j]) for j in range(n)]
        fr = fn(xr)
        if vals[0] <= fr < vals[-2]:
            simplex[-1], vals[-1] = xr, fr
        elif fr < vals[0]:
            xe = [centroid[j] + 2.0 * (xr[j] - centroid[j]) for j in range(n)]
            fe = fn(xe)
            if fe < fr:
                simplex[-1], vals[-1] = xe, fe
            else:
                simplex[-1], vals[-1] = xr, fr
        else:
            xc = [centroid[j] + 0.5 * (simplex[-1][j] - centroid[j]) for j in range(n)]
            fc = fn(xc)
            if fc < vals[-1]:
                simplex[-1], vals[-1] = xc, fc
            else:
                for i in range(1, n + 1):
                    simplex[i] = [simplex[0][j] + 0.5 * (simplex[i][j] - simplex[0][j]) for j in range(n)]
                    vals[i] = fn(simplex[i])
    return simplex[0], vals[0]


# ---------- Эксперимент 1: Пуассон vs Хоукс (Огата) ----------

def simulate_hawkes(rng: random.Random, mu: float, alpha: float, beta: float, horizon: float) -> list[float]:
    """Точная симуляция одномерного процесса Хоукса методом прореживания Огаты."""
    events: list[float] = []
    t = 0.0
    a_state = 0.0
    while True:
        lam_bar = mu + a_state
        u = rng.random()
        t += -math.log(max(u, 1e-15)) / lam_bar
        if t > horizon:
            break
        a_decayed = a_state * math.exp(-beta * (t - (events[-1] if events else 0.0)))
        if rng.random() * lam_bar <= mu + a_decayed:
            events.append(t)
            a_state = a_decayed + alpha
        else:
            a_state = a_decayed
    return events


def hawkes_loglik(events: list[float], horizon: float, mu: float, alpha: float, beta: float) -> float:
    if mu <= 0 or alpha < 0 or beta <= 0 or alpha >= beta:
        return -1e18
    ll = 0.0
    r = 0.0
    prev = 0.0
    for t in events:
        r = math.exp(-beta * (t - prev)) * (r + (1.0 if prev > 0 else 0.0))
        lam = mu + alpha * r
        if lam <= 0:
            return -1e18
        ll += math.log(lam)
        prev = t
    integral = mu * horizon + (alpha / beta) * sum(1.0 - math.exp(-beta * (horizon - t)) for t in events)
    return ll - integral


def hawkes_residuals(events: list[float], mu: float, alpha: float, beta: float) -> list[float]:
    """Приращения компенсатора Δτ_j; при верной модели ~ Exp(1)."""
    deltas: list[float] = []
    r = 0.0
    prev = 0.0
    for t in events:
        dt = t - prev
        exp_term = math.exp(-beta * dt)
        # Интеграл от prev до t интенсивности mu + alpha * r * exp(-beta*(u-prev))
        delta = mu * dt + (alpha * r / beta) * (1.0 - exp_term)
        deltas.append(delta)
        r = exp_term * r + 1.0
        prev = t
    return deltas


def fit_poisson_vs_hawkes(events: list[float], horizon: float) -> dict:
    m = len(events)
    if m < 5 or horizon <= 0:
        return {"events": m, "horizon": horizon, "error": "too few events"}
    lam0 = m / horizon
    ll0 = m * math.log(lam0) - m

    # Параметризация без ограничений: mu=exp(a), eta=sigmoid(b)*0.95, beta=exp(c)
    def neg_ll(params: list[float]) -> float:
        a, b, c = params
        if abs(a) > 20 or abs(b) > 20 or abs(c) > 20:
            return 1e18
        mu = math.exp(a)
        eta = 0.95 / (1.0 + math.exp(-b))
        beta = math.exp(c)
        alpha = eta * beta
        return -hawkes_loglik(events, horizon, mu, alpha, beta)

    best_params = None
    best_nll = 1e18
    avg_dt = horizon / m
    for eta_init in (0.15, 0.45, 0.70):
        for beta_mult in (0.5, 2.0, 8.0):
            beta0 = beta_mult / avg_dt
            mu0 = max(lam0 * (1.0 - eta_init), 1e-12)
            x0 = [math.log(mu0), math.log(eta_init / (0.95 - eta_init)), math.log(beta0)]
            p, nll = nelder_mead(neg_ll, x0)
            if nll < best_nll:
                best_nll, best_params = nll, p

    a, b, c = best_params
    mu = math.exp(a)
    eta = 0.95 / (1.0 + math.exp(-b))
    beta = math.exp(c)
    alpha = eta * beta
    ll1 = -best_nll
    lrt = 2.0 * (ll1 - ll0)

    res_p = hawkes_residuals(events, lam0, 0.0, 1.0)
    res_h = hawkes_residuals(events, mu, alpha, beta)
    ks_p, pval_p = ks_exp1(res_p)
    ks_h, pval_h = ks_exp1(res_h)

    return {
        "events": m,
        "horizon": round(horizon, 2),
        "poisson_lambda": lam0,
        "poisson_ll": round(ll0, 3),
        "poisson_ks_d": round(ks_p, 4),
        "poisson_ks_p": round(pval_p, 4),
        "hawkes_mu": mu,
        "hawkes_alpha": alpha,
        "hawkes_beta": beta,
        "hawkes_eta": round(eta, 4),
        "hawkes_ll": round(ll1, 3),
        "lrt_stat": round(lrt, 3),
        "hawkes_ks_d": round(ks_h, 4),
        "hawkes_ks_p": round(pval_h, 4),
    }


def experiment_hawkes(rng: random.Random) -> dict:
    horizon = 1000.0
    ev_poisson = simulate_hawkes(rng, mu=0.25, alpha=0.0, beta=1.0, horizon=horizon)
    ev_hawkes = simulate_hawkes(rng, mu=0.10, alpha=0.60, beta=1.0, horizon=horizon)
    return {
        "synthetic_poisson_true_eta_0": fit_poisson_vs_hawkes(ev_poisson, horizon),
        "synthetic_hawkes_true_eta_0.6": fit_poisson_vs_hawkes(ev_hawkes, horizon),
    }


# ---------- Эксперимент 2: Dawid–Skene (EM) при n = 2 vs n = 3 ----------

def simulate_observers(
    rng: random.Random, num_samples: int, pi: float, alphas: list[float], betas: list[float]
) -> list[tuple[int, ...]]:
    rows: list[tuple[int, ...]] = []
    for _ in range(num_samples):
        z = 1 if rng.random() < pi else 0
        obs = []
        for a, b in zip(alphas, betas):
            if z == 0:
                obs.append(1 if rng.random() < a else 0)
            else:
                obs.append(0 if rng.random() < b else 1)
        rows.append(tuple(obs))
    return rows


def dawid_skene_em(
    rows: list[tuple[int, ...]], init_pi: float, init_alphas: list[float], init_betas: list[float], iters: int = 120
) -> dict:
    n_obs = len(init_alphas)
    counts: dict[tuple[int, ...], int] = {}
    for r in rows:
        counts[r] = counts.get(r, 0) + 1
    total = len(rows)

    pi = init_pi
    alphas = list(init_alphas)
    betas = list(init_betas)
    ll = -1e18

    for _ in range(iters):
        # E-шаг по уникальным битовым векторам наблюдений
        e_z1_sum = 0.0
        num_a = [0.0] * n_obs
        num_b = [0.0] * n_obs
        e_z0_sum = 0.0
        new_ll = 0.0

        for pat, cnt in counts.items():
            p0 = 1.0 - pi
            p1 = pi
            for i, y in enumerate(pat):
                if y == 1:
                    p0 *= alphas[i]
                    p1 *= 1.0 - betas[i]
                else:
                    p0 *= 1.0 - alphas[i]
                    p1 *= betas[i]
            denom = p0 + p1
            if denom <= 0:
                continue
            new_ll += cnt * math.log(denom)
            q1 = p1 / denom
            q0 = 1.0 - q1
            e_z1_sum += cnt * q1
            e_z0_sum += cnt * q0
            for i, y in enumerate(pat):
                if y == 1:
                    num_a[i] += cnt * q0
                else:
                    num_b[i] += cnt * q1

        # M-шаг
        pi = min(max(e_z1_sum / total, 1e-6), 1.0 - 1e-6)
        for i in range(n_obs):
            alphas[i] = min(max(num_a[i] / max(e_z0_sum, 1e-9), 1e-6), 1.0 - 1e-6)
            betas[i] = min(max(num_b[i] / max(e_z1_sum, 1e-9), 1e-6), 1.0 - 1e-6)
        if abs(new_ll - ll) < 1e-9:
            ll = new_ll
            break
        ll = new_ll

    return {
        "pi": round(pi, 5),
        "alphas": [round(x, 5) for x in alphas],
        "betas": [round(x, 5) for x in betas],
        "loglik": round(ll, 3),
    }


def experiment_identifiability(rng: random.Random) -> dict:
    true_pi = 0.02
    a2, b2 = [0.01, 0.03], [0.10, 0.20]
    a3, b3 = [0.01, 0.03, 0.02], [0.10, 0.20, 0.15]

    rows2 = simulate_observers(rng, 20000, true_pi, a2, b2)
    rows3 = simulate_observers(rng, 20000, true_pi, a3, b3)

    # При n = 2 две разные инициализации сходятся к разным π при одинаковом правдоподобии
    fit2_a = dawid_skene_em(rows2, 0.01, [0.02, 0.02], [0.05, 0.05])
    fit2_b = dawid_skene_em(rows2, 0.15, [0.005, 0.04], [0.40, 0.10])

    # При n = 3 обе инициализации сходятся к истинным параметрам
    fit3_a = dawid_skene_em(rows3, 0.01, [0.02, 0.02, 0.02], [0.05, 0.05, 0.05])
    fit3_b = dawid_skene_em(rows3, 0.15, [0.005, 0.04, 0.03], [0.40, 0.10, 0.25])

    return {
        "true_n2": {"pi": true_pi, "alphas": a2, "betas": b2},
        "n2_init_a": fit2_a,
        "n2_init_b": fit2_b,
        "true_n3": {"pi": true_pi, "alphas": a3, "betas": b3},
        "n3_init_a": fit3_a,
        "n3_init_b": fit3_b,
    }


# ---------- Эксперимент 3: static k vs k*(V) vs Online CRC ----------

def optimal_k_geom(value: float, c0: float, q: float, c_scale: float = 1.0) -> int:
    """Утверждение 1: замкнутый минимум c0*k + V*C*q^k по k >= 1."""
    x = math.log(max(value * c_scale * math.log(1.0 / q) / c0, 1e-12)) / math.log(1.0 / q)
    cands = {max(1, math.floor(x)), max(1, math.ceil(x))}
    return min(cands, key=lambda k: c0 * k + value * c_scale * (q ** k))


def experiment_confirmation_strategies(rng: random.Random) -> dict:
    total_blocks = 12000
    shift_at = 6000
    alpha_target = 0.01  # допустимый риск P(D_t >= k_t)

    # Поток со сменой режима: сначала q=0.35 (быстро затухает), затем q=0.72 (шторм)
    depths: list[int] = []
    for t in range(total_blocks):
        if rng.random() < 0.04:
            q = 0.35 if t < shift_at else 0.72
            d = 1
            while rng.random() < q and d < 30:
                d += 1
            depths.append(d)
        else:
            depths.append(0)

    def eval_strategy(ks: list[int]) -> dict:
        errs = sum(1 for d, k in zip(depths, ks) if d >= k)
        return {
            "empirical_risk": round(errs / total_blocks, 5),
            "risk_post_shift": round(
                sum(1 for d, k in zip(depths[shift_at:], ks[shift_at:]) if d >= k) / (total_blocks - shift_at), 5
            ),
            "avg_latency_blocks": round(sum(ks) / total_blocks, 3),
        }

    # 1) Статический порог k = 3
    ks_static = [3] * total_blocks

    # 2) Параметрический k*(V) по старому режиму (не видит смену режима)
    k_param_val = optimal_k_geom(value=1000.0, c0=1.0, q=0.35, c_scale=0.04)
    ks_param = [k_param_val] * total_blocks

    # 3) Адаптивный Online CRC со скользящим окном W
    window = 1000
    k_max = 20
    ks_crc: list[int] = []
    hist: list[int] = []
    for d in depths:
        if len(hist) < 100:
            k_t = 3
        else:
            recent = hist[-window:]
            m = len(recent)
            k_t = k_max
            for k in range(1, k_max + 1):
                r_hat = sum(1 for x in recent if x >= k) / m
                if (m / (m + 1)) * r_hat + 1.0 / (m + 1) <= alpha_target:
                    k_t = k
                    break
        ks_crc.append(k_t)
        hist.append(d)

    return {
        "alpha_target": alpha_target,
        "shift_at_block": shift_at,
        "static_k_3": eval_strategy(ks_static),
        "parametric_k_star_fixed_regime": {"k": k_param_val, **eval_strategy(ks_param)},
        "online_crc_window_1000": eval_strategy(ks_crc),
    }


# ---------- Разбор реального среза reorgwatch ----------

def analyze_reorgwatch_csv(path: Path, chain: str = "eth", min_providers: int = 2) -> dict:
    """Читает CSV формата: chain,provider,observed_epoch_s,lca_hash,depth."""
    groups: dict[str, dict] = {}
    with path.open("r", encoding="utf-8") as f:
        reader = csv.DictReader(f)
        for row in reader:
            if row["chain"] != chain:
                continue
            lca = row["lca_hash"]
            g = groups.setdefault(lca, {"t": float(row["observed_epoch_s"]), "depth": 0, "provs": set()})
            g["t"] = min(g["t"], float(row["observed_epoch_s"]))
            g["depth"] = max(g["depth"], int(row["depth"]))
            g["provs"].add(row["provider"])

    confirmed = sorted(g["t"] for g in groups.values() if len(g["provs"]) >= min_providers)
    if len(confirmed) < 5:
        return {"chain": chain, "confirmed_events": len(confirmed), "error": "too few events"}
    t0 = confirmed[0]
    events = [t - t0 for t in confirmed]
    horizon = events[-1]
    res = fit_poisson_vs_hawkes(events, horizon)
    res["chain"] = chain
    res["min_providers"] = min_providers
    return res


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--seed", type=int, default=42)
    parser.add_argument("--out", type=Path, default=Path("results/experiments.json"))
    parser.add_argument("--events-csv", type=Path, default=None)
    parser.add_argument("--chain", type=str, default="eth")
    args = parser.parse_args()

    rng = random.Random(args.seed)
    report: dict = {
        "seed": args.seed,
        "experiment_1_hawkes": experiment_hawkes(rng),
        "experiment_2_dawid_skene_identifiability": experiment_identifiability(rng),
        "experiment_3_confirmation_strategies": experiment_confirmation_strategies(rng),
    }
    if args.events_csv is not None and args.events_csv.exists():
        report["reorgwatch_real_data"] = analyze_reorgwatch_csv(args.events_csv, chain=args.chain)

    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(json.dumps(report, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
