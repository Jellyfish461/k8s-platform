-- +goose Up
ALTER TABLE targets
    ADD COLUMN kube_context text NOT NULL DEFAULT '',
    ADD COLUMN cluster_id text REFERENCES targets(id) ON DELETE RESTRICT;

CREATE INDEX targets_cluster_idx ON targets (cluster_id);

UPDATE targets
SET cluster_id = (
    SELECT id
    FROM targets AS clusters
    WHERE clusters.kind = 'cluster'
    ORDER BY clusters.created_at ASC, clusters.id ASC
    LIMIT 1
)
WHERE kind = 'middleware'
  AND cluster_id IS NULL
  AND (SELECT count(*) FROM targets WHERE kind = 'cluster') = 1;

ALTER TABLE targets
    ADD CONSTRAINT targets_cluster_scope CHECK (
        (kind = 'cluster' AND cluster_id IS NULL)
        OR (kind = 'middleware' AND kube_context = '')
    );

-- +goose Down
ALTER TABLE targets DROP CONSTRAINT targets_cluster_scope;
DROP INDEX targets_cluster_idx;
ALTER TABLE targets
    DROP COLUMN cluster_id,
    DROP COLUMN kube_context;
