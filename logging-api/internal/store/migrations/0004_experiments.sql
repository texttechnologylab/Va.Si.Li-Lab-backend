-- Experiments and session assignments (stage 7). Both are append-only: every change is a new row with the next
-- version, who made it and why; the current state is the row with the highest version. The version is part of
-- the key, so merges never remove history and only an identical retry of the same version collapses.

-- One scheduled interview (or pilot, or test), keyed by a stable UUID; schedule_code is the survey token.
CREATE TABLE IF NOT EXISTS experiment
(
    experiment_id UUID,
    version       UInt64,
    schedule_code String,
    name          String,
    is_test       Bool,
    status        LowCardinality(String),
    source        LowCardinality(String),
    notes         String,
    author        String,
    reason        String,
    updated_at    DateTime64(6, 'UTC')
)
ENGINE = ReplacingMergeTree
ORDER BY (experiment_id, version);

-- Corrections of what a session's client claimed: experiment, participant slot, role, inclusion.
-- experiment_id is the nil UUID when the session belongs to no experiment.
CREATE TABLE IF NOT EXISTS session_assignment
(
    session_id    UUID,
    version       UInt64,
    experiment_id UUID,
    participant   String,
    role          String,
    included      Bool,
    reason        String,
    author        String,
    decided_at    DateTime64(6, 'UTC')
)
ENGINE = ReplacingMergeTree
ORDER BY (session_id, version);
