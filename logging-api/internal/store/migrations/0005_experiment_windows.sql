-- When an experiment ran in a room (stage 7, set on the overview page). Sessions in that room overlapping the window
-- belong to the experiment unless an assignment says otherwise, so headsets never need to know the experiment and
-- late uploads still land in the right one. Append-only like experiment: starting writes version 1, stopping
-- version 2 with stopped_at set; stopped_at is 0 (the epoch) while the window runs.
CREATE TABLE IF NOT EXISTS experiment_window
(
    window_id     UUID,
    version       UInt64,
    experiment_id UUID,
    room          String,
    started_at    DateTime64(6, 'UTC'),
    stopped_at    DateTime64(6, 'UTC'),
    author        String,
    changed_at    DateTime64(6, 'UTC')
)
ENGINE = ReplacingMergeTree
ORDER BY (window_id, version);
