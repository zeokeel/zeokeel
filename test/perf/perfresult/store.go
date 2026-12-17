package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store 是性能结果库（独立的 PostgreSQL 库，schema perf）：每次运行一行 run，指标与阈值按运行保存，用于跨里程碑对比
// （第 17.1 节 "结果入库对比"）。
type Store struct {
	Pool *pgxpool.Pool
}

const schemaSQL = `
CREATE SCHEMA IF NOT EXISTS perf;
CREATE TABLE IF NOT EXISTS perf.run (
  id         bigserial PRIMARY KEY,
  label      text NOT NULL,
  revision   text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS run_label ON perf.run (label, id DESC);
CREATE TABLE IF NOT EXISTS perf.metric (
  run_id   bigint NOT NULL REFERENCES perf.run (id) ON DELETE CASCADE,
  scenario text NOT NULL,
  name     text NOT NULL,
  stat     text NOT NULL,
  value    double precision NOT NULL,
  PRIMARY KEY (run_id, scenario, name, stat)
);
CREATE TABLE IF NOT EXISTS perf.threshold (
  run_id   bigint NOT NULL REFERENCES perf.run (id) ON DELETE CASCADE,
  scenario text NOT NULL,
  metric   text NOT NULL,
  expr     text NOT NULL,
  ok       boolean NOT NULL,
  PRIMARY KEY (run_id, scenario, metric, expr)
);`

// Migrate 建立结果表（可重复执行）。
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.Pool.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("建立结果表：%w", err)
	}
	return nil
}

// Insert 在一个事务中写入一次运行的全部场景结果，返回运行 ID。
func (s *Store) Insert(ctx context.Context, label, revision string, sums []*Summary) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO perf.run (label, revision) VALUES ($1, $2) RETURNING id`, label, revision).Scan(&id); err != nil {
			return err
		}
		var rows [][]any
		var ths [][]any
		for _, sum := range sums {
			for _, m := range sum.Metrics {
				rows = append(rows, []any{id, m.Scenario, m.Name, m.Stat, m.Value})
			}
			for _, t := range sum.Thresholds {
				ths = append(ths, []any{id, t.Scenario, t.Metric, t.Expr, t.OK})
			}
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"perf", "metric"}, []string{"run_id", "scenario", "name", "stat", "value"}, pgx.CopyFromRows(rows)); err != nil {
			return err
		}
		_, err := tx.CopyFrom(ctx, pgx.Identifier{"perf", "threshold"}, []string{"run_id", "scenario", "metric", "expr", "ok"}, pgx.CopyFromRows(ths))
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("写入结果：%w", err)
	}
	return id, nil
}

// Load 读取一次运行的指标与阈值。
func (s *Store) Load(ctx context.Context, runID int64) ([]Metric, []Threshold, error) {
	rows, err := s.Pool.Query(ctx, `SELECT scenario, name, stat, value FROM perf.metric WHERE run_id = $1 ORDER BY scenario, name, stat`, runID)
	if err != nil {
		return nil, nil, err
	}
	ms, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Metric])
	if err != nil {
		return nil, nil, err
	}
	rows, err = s.Pool.Query(ctx, `SELECT scenario, metric, expr, ok FROM perf.threshold WHERE run_id = $1 ORDER BY scenario, metric, expr`, runID)
	if err != nil {
		return nil, nil, err
	}
	ths, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Threshold])
	return ms, ths, err
}

// Previous 返回 runID 之前最近的一次运行。
func (s *Store) Previous(ctx context.Context, runID int64) (int64, error) {
	return s.one(ctx, `SELECT id FROM perf.run WHERE id < $1 ORDER BY id DESC LIMIT 1`, runID)
}

// LatestWithLabel 返回 before 之前、标签为 label 的最近一次运行（例如上一个里程碑的基线）。
func (s *Store) LatestWithLabel(ctx context.Context, label string, before int64) (int64, error) {
	return s.one(ctx, `SELECT id FROM perf.run WHERE label = $1 AND id < $2 ORDER BY id DESC LIMIT 1`, label, before)
}

func (s *Store) one(ctx context.Context, q string, args ...any) (int64, error) {
	var id int64
	err := s.Pool.QueryRow(ctx, q, args...).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errors.New("没有可对比的基线运行")
	}
	return id, err
}
