#!/bin/sh
# Выгрузка текущего среза событий reorgwatch с VPS и запуск analysis/experiments.py.
set -eu

VPS="${VPS:-root@136.234.16.242}"
OUT_CSV="${OUT_CSV:-results/raw/reorgs.csv}"
mkdir -p "$(dirname "$OUT_CSV")"

ssh -o BatchMode=yes "$VPS" \
  "sudo -u postgres psql -d veridex --csv -c \"SELECT chain, provider, EXTRACT(EPOCH FROM observed_at) AS observed_epoch_s, lca_hash, depth FROM reorgwatch.reorgs ORDER BY observed_at\"" \
  > "$OUT_CSV"

python3 analysis/experiments.py --events-csv "$OUT_CSV" --chain eth --out results/experiments.json
