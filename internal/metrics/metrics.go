// Package metrics - коллекторы Prometheus индексатора. Метрики регистрируются
// в переданном реестре, а не в глобальном: тесты и несколько экземпляров в
// одном процессе не мешают друг другу
package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/dekhovalyg/veridex/internal/entity"
)

const namespace = "veridex"

// Indexer реализует syncer.Metrics
type Indexer struct {
	chainHead      *prometheus.GaugeVec
	indexTip       prometheus.Gauge
	lag            prometheus.Gauge
	blocks         prometheus.Counter
	logs           prometheus.Counter
	reorgs         prometheus.Counter
	reorgDepth     prometheus.Histogram
	logsRemoved    prometheus.Counter
	rollback       prometheus.Histogram
	inconsistent   *prometheus.CounterVec
	halted         prometheus.Gauge
	stepDuration   prometheus.Histogram
	stepErrors     prometheus.Counter
	lastLatestHead uint64
}

func NewIndexer(reg prometheus.Registerer, schema string) *Indexer {
	labels := prometheus.Labels{"schema": schema}
	f := func(opts prometheus.Opts) prometheus.Opts {
		opts.Namespace, opts.ConstLabels = namespace, labels
		return opts
	}

	m := &Indexer{
		chainHead: prometheus.NewGaugeVec(prometheus.GaugeOpts(f(prometheus.Opts{
			Name: "chain_head", Help: "Вершины цепочки по данным источника",
		})), []string{"tag"}),
		indexTip: prometheus.NewGauge(prometheus.GaugeOpts(f(prometheus.Opts{
			Name: "index_tip", Help: "Высота последнего сохранённого блока",
		}))),
		lag: prometheus.NewGauge(prometheus.GaugeOpts(f(prometheus.Opts{
			Name: "index_lag_blocks", Help: "Отставание tip от головы источника",
		}))),
		blocks: prometheus.NewCounter(prometheus.CounterOpts(f(prometheus.Opts{
			Name: "blocks_indexed_total", Help: "Сохранено блоков",
		}))),
		logs: prometheus.NewCounter(prometheus.CounterOpts(f(prometheus.Opts{
			Name: "logs_indexed_total", Help: "Сохранено логов",
		}))),
		reorgs: prometheus.NewCounter(prometheus.CounterOpts(f(prometheus.Opts{
			Name: "reorgs_total", Help: "Обработано реорганизаций",
		}))),
		reorgDepth: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: namespace, ConstLabels: labels,
			Name: "reorg_depth", Help: "Глубина реорганизаций, блоков",
			Buckets: []float64{1, 2, 3, 4, 6, 8, 12, 16, 32, 64, 128},
		}),
		logsRemoved: prometheus.NewCounter(prometheus.CounterOpts(f(prometheus.Opts{
			Name: "logs_removed_total", Help: "Удалено логов при откатах",
		}))),
		rollback: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: namespace, ConstLabels: labels,
			Name: "rollback_duration_seconds", Help: "Время обработки реорганизации: поиск предка и откат",
			Buckets: prometheus.ExponentialBuckets(0.001, 2, 14),
		}),
		inconsistent: prometheus.NewCounterVec(prometheus.CounterOpts(f(prometheus.Opts{
			Name: "source_inconsistencies_total", Help: "Противоречивые или устаревшие ответы источника",
		})), []string{"kind"}),
		halted: prometheus.NewGauge(prometheus.GaugeOpts(f(prometheus.Opts{
			Name: "halted", Help: "1 - индексатор остановлен и ждёт оператора",
		}))),
		stepDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: namespace, ConstLabels: labels,
			Name: "sync_step_duration_seconds", Help: "Длительность шага синхронизации",
			Buckets: prometheus.ExponentialBuckets(0.001, 2, 16),
		}),
		stepErrors: prometheus.NewCounter(prometheus.CounterOpts(f(prometheus.Opts{
			Name: "sync_step_errors_total", Help: "Шаги, завершившиеся ошибкой",
		}))),
	}
	reg.MustRegister(m.chainHead, m.indexTip, m.lag, m.blocks, m.logs, m.reorgs, m.reorgDepth,
		m.logsRemoved, m.rollback, m.inconsistent, m.halted, m.stepDuration, m.stepErrors)
	return m
}

func (m *Indexer) Heads(h entity.HeadNumbers) {
	m.chainHead.WithLabelValues("latest").Set(float64(h.Latest))
	m.chainHead.WithLabelValues("safe").Set(float64(h.Safe))
	m.chainHead.WithLabelValues("finalized").Set(float64(h.Finalized))
	m.lastLatestHead = h.Latest
}

func (m *Indexer) Appended(blocks, logs int, tip uint64) {
	m.blocks.Add(float64(blocks))
	m.logs.Add(float64(logs))
	m.indexTip.Set(float64(tip))
	if m.lastLatestHead >= tip {
		m.lag.Set(float64(m.lastLatestHead - tip))
	} else {
		m.lag.Set(0)
	}
}

func (m *Indexer) Reorg(r entity.Reorg, took time.Duration) {
	m.reorgs.Inc()
	m.reorgDepth.Observe(float64(r.Depth))
	m.logsRemoved.Add(float64(r.LogsRemoved))
	m.rollback.Observe(took.Seconds())
	m.indexTip.Set(float64(r.Ancestor.Number))
}

func (m *Indexer) Inconsistent(kind string) { m.inconsistent.WithLabelValues(kind).Inc() }
func (m *Indexer) Halted()                  { m.halted.Set(1) }

// Step - наблюдение за шагом из воркера
func (m *Indexer) Step(took time.Duration, err error) {
	m.stepDuration.Observe(took.Seconds())
	if err != nil {
		m.stepErrors.Inc()
	}
}

// NewRegistry - реестр со стандартными метриками процесса и рантайма Go
func NewRegistry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return reg
}

func Handler(reg *prometheus.Registry) http.Handler {
	return promhttp.HandlerFor(reg, promhttp.HandlerOpts{Registry: reg})
}
