// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MaxStoryItems bounds the item set a clustering run reads.
const MaxStoryItems = 500

// StoryItem is one stored item considered for story clustering.
type StoryItem struct {
	ID        string
	Source    string
	Title     string
	Link      string
	Summary   string
	Published time.Time
	Score     int
}

// StoryCluster is one persisted story group.
type StoryCluster struct {
	ID                   string
	RepresentativeItemID string
	Method               string
	Confidence           float64
	Items                []StoryClusterItem
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// StoryClusterItem is one member of a persisted story cluster.
type StoryClusterItem struct {
	ItemID   string
	Position int
}

const storyClusterSchema = `
CREATE TABLE IF NOT EXISTS story_clusters (
	id                     TEXT PRIMARY KEY,
	representative_item_id TEXT NOT NULL,
	method                 TEXT NOT NULL DEFAULT '',
	confidence             REAL NOT NULL DEFAULT 0,
	created_at             TIMESTAMP NOT NULL,
	updated_at             TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_story_clusters_representative ON story_clusters(representative_item_id);
`

const storyClusterSchemaPG = `
CREATE TABLE IF NOT EXISTS story_clusters (
	id                     TEXT PRIMARY KEY,
	representative_item_id TEXT NOT NULL,
	method                 TEXT NOT NULL DEFAULT '',
	confidence             DOUBLE PRECISION NOT NULL DEFAULT 0,
	created_at             TIMESTAMPTZ NOT NULL,
	updated_at             TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_story_clusters_representative ON story_clusters(representative_item_id);
`

const storyClusterItemSchema = `
CREATE TABLE IF NOT EXISTS story_cluster_items (
	cluster_id TEXT NOT NULL,
	item_id    TEXT NOT NULL,
	item_rank  INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (cluster_id, item_id)
);
CREATE INDEX IF NOT EXISTS idx_story_cluster_items_item ON story_cluster_items(item_id);
`

const storyClusterItemSchemaPG = `
CREATE TABLE IF NOT EXISTS story_cluster_items (
	cluster_id TEXT NOT NULL,
	item_id    TEXT NOT NULL,
	item_rank  INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (cluster_id, item_id)
);
CREATE INDEX IF NOT EXISTS idx_story_cluster_items_item ON story_cluster_items(item_id);
`

// StoryItems returns stored items for clustering, newest first and bounded. The
// demo item is left out.
func (s *Store) StoryItems(ctx context.Context, limit int) ([]StoryItem, error) {
	if limit < 1 || limit > MaxStoryItems {
		return nil, fmt.Errorf("story item limit must be between 1 and %d", MaxStoryItems)
	}
	noDemo, args := demoExclusion("")
	args = append(args, limit)
	rows, err := s.query(ctx, `SELECT id, source, title, COALESCE(link, ''), COALESCE(summary, ''),
		published_at, created_at, COALESCE(llm_score, 0)
		FROM items
		WHERE trim(id) <> '' AND trim(source) <> '' AND trim(title) <> ''
			AND `+noDemo+`
		ORDER BY `+itemDate+` DESC, id ASC
		LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("query story items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]StoryItem, 0, limit)
	for rows.Next() {
		var (
			item      StoryItem
			published sql.NullTime
			firstSeen time.Time
		)
		if err := rows.Scan(&item.ID, &item.Source, &item.Title, &item.Link, &item.Summary,
			&published, &firstSeen, &item.Score); err != nil {
			return nil, fmt.Errorf("scan story item: %w", err)
		}
		if published.Valid {
			item.Published = utcTime(published.Time)
		} else {
			item.Published = utcTime(firstSeen)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate story items: %w", err)
	}
	return items, nil
}

// ReplaceStoryClusters atomically replaces clustering metadata. It never writes
// to the items table.
func (s *Store) ReplaceStoryClusters(ctx context.Context, clusters []StoryCluster) error {
	for _, cluster := range clusters {
		if err := validateStoryCluster(cluster); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin story cluster replacement: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := s.txExec(ctx, tx, `DELETE FROM story_cluster_items`); err != nil {
		return fmt.Errorf("clear story cluster items: %w", err)
	}
	if _, err := s.txExec(ctx, tx, `DELETE FROM story_clusters`); err != nil {
		return fmt.Errorf("clear story clusters: %w", err)
	}

	clusterStmt, err := s.prepareTx(ctx, tx, `INSERT INTO story_clusters
		(id, representative_item_id, method, confidence, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare story cluster insert: %w", err)
	}
	defer func() { _ = clusterStmt.Close() }()
	itemStmt, err := s.prepareTx(ctx, tx, `INSERT INTO story_cluster_items
		(cluster_id, item_id, item_rank) VALUES (?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare story cluster item insert: %w", err)
	}
	defer func() { _ = itemStmt.Close() }()

	for _, cluster := range clusters {
		created := cluster.CreatedAt
		if created.IsZero() {
			created = time.Now()
		}
		updated := cluster.UpdatedAt
		if updated.IsZero() {
			updated = time.Now()
		}
		if _, err := clusterStmt.ExecContext(ctx, cluster.ID, cluster.RepresentativeItemID,
			cluster.Method, cluster.Confidence, sqlTime(created), sqlTime(updated)); err != nil {
			return fmt.Errorf("insert story cluster %s: %w", cluster.ID, err)
		}
		for _, item := range cluster.Items {
			if _, err := itemStmt.ExecContext(ctx, cluster.ID, item.ItemID, item.Position); err != nil {
				return fmt.Errorf("insert story cluster item %s/%s: %w", cluster.ID, item.ItemID, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit story clusters: %w", err)
	}
	return nil
}

// StoryClusters returns every persisted story cluster.
func (s *Store) StoryClusters(ctx context.Context) ([]StoryCluster, error) {
	return s.queryStoryClusters(ctx, "")
}

// HasStoryClusters reports whether any story cluster is persisted. Callers use
// it to skip a rebuild that cannot change the stored clusters.
func (s *Store) HasStoryClusters(ctx context.Context) (bool, error) {
	var one int
	err := s.queryRow(ctx, `SELECT 1 FROM story_clusters LIMIT 1`).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check story clusters: %w", err)
	}
	return true, nil
}

// StoryClustersForItems returns the clusters that contain at least one of ids.
func (s *Store) StoryClustersForItems(ctx context.Context, ids []string) ([]StoryCluster, error) {
	ids = uniqueStoryIDs(ids)
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return s.queryStoryClusters(ctx,
		`WHERE c.id IN (SELECT cluster_id FROM story_cluster_items WHERE item_id IN (`+
			strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`))`, args...)
}

// The JOIN drops no cluster: every cluster has at least one item.
func (s *Store) queryStoryClusters(ctx context.Context, where string, args ...any) ([]StoryCluster, error) {
	rows, err := s.query(ctx, `SELECT c.id, c.representative_item_id, c.method, c.confidence,
		c.created_at, c.updated_at, ci.item_id, ci.item_rank
		FROM story_clusters c JOIN story_cluster_items ci ON ci.cluster_id = c.id `+where+`
		ORDER BY c.id ASC, ci.item_rank ASC, ci.item_id ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("query story clusters: %w", err)
	}
	defer func() { _ = rows.Close() }()

	clusters := make([]StoryCluster, 0)
	for rows.Next() {
		var (
			cluster   StoryCluster
			item      StoryClusterItem
			createdAt time.Time
			updatedAt time.Time
		)
		if err := rows.Scan(&cluster.ID, &cluster.RepresentativeItemID, &cluster.Method,
			&cluster.Confidence, &createdAt, &updatedAt, &item.ItemID, &item.Position); err != nil {
			return nil, fmt.Errorf("scan story cluster: %w", err)
		}
		if n := len(clusters); n > 0 && clusters[n-1].ID == cluster.ID {
			clusters[n-1].Items = append(clusters[n-1].Items, item)
			continue
		}
		cluster.CreatedAt = utcTime(createdAt)
		cluster.UpdatedAt = utcTime(updatedAt)
		cluster.Items = []StoryClusterItem{item}
		clusters = append(clusters, cluster)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate story clusters: %w", err)
	}
	return clusters, nil
}

// validateStoryCluster rejects a cluster without an ID, representative or
// items, or whose representative is not among its items.
func validateStoryCluster(cluster StoryCluster) error {
	if strings.TrimSpace(cluster.ID) == "" {
		return fmt.Errorf("story cluster id is required")
	}
	if strings.TrimSpace(cluster.RepresentativeItemID) == "" {
		return fmt.Errorf("story cluster %s representative is required", cluster.ID)
	}
	if len(cluster.Items) == 0 {
		return fmt.Errorf("story cluster %s has no items", cluster.ID)
	}
	found := false
	for _, item := range cluster.Items {
		if strings.TrimSpace(item.ItemID) == "" {
			return fmt.Errorf("story cluster %s has a blank item id", cluster.ID)
		}
		if item.ItemID == cluster.RepresentativeItemID {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("story cluster %s representative is not a member", cluster.ID)
	}
	return nil
}

// uniqueStoryIDs trims, drops empty and deduplicates ids, preserving order.
func uniqueStoryIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
