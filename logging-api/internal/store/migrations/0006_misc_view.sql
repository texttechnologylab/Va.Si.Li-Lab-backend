-- misc.event records with their key as a column; value is the event's JSON object (read it with JSONExtract*).
CREATE VIEW IF NOT EXISTS misc AS
SELECT
    run_id, session_id, device_id, seq, mono_us, utc_us, frame,
    JSONExtractString(data, 'key')  AS key,
    JSONExtractString(data, 'data') AS value
FROM raw_record FINAL
WHERE channel = 'misc.event';
