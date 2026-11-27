-- Typed views over raw_record (stage 4). Plain views: nothing to backfill or rebuild, always consistent with raw.
-- Replace one with a materialized table only when a query on it is measured to be too slow.
-- Poses are flattened to px, py, pz (metres, Unity world space) and rx, ry, rz, rw (quaternion).

-- Player poses: head, root, trackingSpace and both hands in one place.
CREATE VIEW IF NOT EXISTS player_pose AS
SELECT
    run_id, session_id, device_id, seq, mono_us, utc_us, frame,
    replaceOne(channel, 'player.', '') AS part,
    JSONExtractString(data, 'side')  AS side,
    JSONExtractFloat(data, 'position', 'x') AS px,
    JSONExtractFloat(data, 'position', 'y') AS py,
    JSONExtractFloat(data, 'position', 'z') AS pz,
    JSONExtractFloat(data, 'rotation', 'x') AS rx,
    JSONExtractFloat(data, 'rotation', 'y') AS ry,
    JSONExtractFloat(data, 'rotation', 'z') AS rz,
    JSONExtractFloat(data, 'rotation', 'w') AS rw
FROM raw_record FINAL
WHERE channel IN ('player.head', 'player.root', 'player.trackingSpace', 'player.hand');

-- Object life cycle and motion: spawn, pose while moving (logged by the owner), rest, despawn.
-- A trajectory is the pose rows of one object_id ordered by mono_us; 'rest' is its final pose.
CREATE VIEW IF NOT EXISTS object_motion AS
SELECT
    run_id, session_id, device_id, channel, seq, mono_us, utc_us, frame,
    JSONExtractString(data, 'objectId') AS object_id,
    replaceOne(channel, 'object.', '') AS kind,
    -- A plain cast: comparing the LowCardinality column would give a LowCardinality(UInt8) column, which ClickHouse refuses
    CAST(channel != 'object.despawn', 'UInt8') AS has_pose,
    JSONExtractFloat(data, 'position', 'x') AS px,
    JSONExtractFloat(data, 'position', 'y') AS py,
    JSONExtractFloat(data, 'position', 'z') AS pz,
    JSONExtractFloat(data, 'rotation', 'x') AS rx,
    JSONExtractFloat(data, 'rotation', 'y') AS ry,
    JSONExtractFloat(data, 'rotation', 'z') AS rz,
    JSONExtractFloat(data, 'rotation', 'w') AS rw
FROM raw_record FINAL
WHERE channel IN ('object.spawn', 'object.pose', 'object.rest', 'object.despawn');

-- Grabs and UI selections; target is the grabbed object or the UI element.
CREATE VIEW IF NOT EXISTS interaction AS
SELECT
    run_id, session_id, device_id, channel, seq, mono_us, utc_us, frame,
    JSONExtractString(data, 'action')     AS action,
    JSONExtractString(data, 'side')       AS side,
    JSONExtractString(data, 'input')      AS input,
    JSONExtractString(data, 'interactor') AS interactor,
    if(channel = 'interaction.grab', JSONExtractString(data, 'objectId'), JSONExtractString(data, 'elementId'))     AS target_id,
    if(channel = 'interaction.grab', JSONExtractString(data, 'objectName'), JSONExtractString(data, 'elementName')) AS target_name
FROM raw_record FINAL
WHERE channel IN ('interaction.grab', 'interaction.ui');
