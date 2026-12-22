-- Which participant list of a study a headset runs (e.g. NegUnc's list number 1-144). A headset claims the next free
-- list when the app starts, sends a heartbeat while it runs and reports the end; the operator page shows them. Append
-- only like experiment: every change (heartbeat, completion, release) is a new row with the next version.
-- status: open, completed or released; an open claim without a heartbeat for a while counts as expired (in the API).
CREATE TABLE IF NOT EXISTS study_claim
(
    claim_id    UUID,
    version     UInt64,
    study       LowCardinality(String),
    list_number UInt32,
    lists       UInt32,
    is_test     Bool,
    status      LowCardinality(String),
    session_id  UUID,
    device_id   UUID,
    code        String,
    note        String,
    author      String,
    claimed_at  DateTime64(6, 'UTC'),
    seen_at     DateTime64(6, 'UTC'),
    changed_at  DateTime64(6, 'UTC')
)
ENGINE = ReplacingMergeTree
ORDER BY (study, claim_id, version);
