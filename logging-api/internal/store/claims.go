package store

import (
	"context"
	"encoding/json"
)

const noUUID = "00000000-0000-0000-0000-000000000000"

func orNil(id string) string {
	if id == "" {
		return noUUID
	}
	return id
}

func (s *ClickHouseStore) SaveClaim(ctx context.Context, c Claim) error {
	row, err := json.Marshal(map[string]any{
		"claim_id":    c.ID,
		"version":     c.Version,
		"study":       c.Study,
		"list_number": c.ListNumber,
		"lists":       c.Lists,
		"is_test":     c.Test,
		"status":      c.Status,
		"session_id":  orNil(c.Session),
		"device_id":   orNil(c.Device),
		"code":        c.Code,
		"note":        c.Note,
		"author":      c.Author,
		"claimed_at":  clickHouseMicros(c.ClaimedUTCUs),
		"seen_at":     clickHouseMicros(c.SeenUTCUs),
		"changed_at":  clickHouseMicros(c.ChangedUTCUs),
	})
	if err != nil {
		return err
	}
	return s.client.Insert(ctx, "INSERT INTO study_claim FORMAT JSONEachRow", row, nil)
}

func (s *ClickHouseStore) Claims(ctx context.Context, study string) ([]Claim, error) {
	claims := []Claim{}
	// Columns renamed first, as in Experiments
	err := s.client.Query(ctx, `
		SELECT
			toString(c_id) AS id,
			max(c_version) AS version,
			argMax(c_study, c_version) AS study,
			argMax(c_list, c_version) AS listNumber,
			argMax(c_lists, c_version) AS lists,
			argMax(c_test, c_version) AS test,
			argMax(c_status, c_version) AS status,
			replaceOne(toString(argMax(c_session, c_version)), '`+noUUID+`', '') AS session,
			replaceOne(toString(argMax(c_device, c_version)), '`+noUUID+`', '') AS device,
			argMax(c_code, c_version) AS code,
			argMax(c_note, c_version) AS note,
			argMax(c_author, c_version) AS author,
			toUnixTimestamp64Micro(argMax(c_claimed, c_version)) AS claimedUtcUs,
			toUnixTimestamp64Micro(argMax(c_seen, c_version)) AS seenUtcUs,
			toUnixTimestamp64Micro(argMax(c_changed, c_version)) AS changedUtcUs
		FROM
		(
			SELECT claim_id AS c_id, version AS c_version, study AS c_study, list_number AS c_list, lists AS c_lists,
				is_test AS c_test, status AS c_status, session_id AS c_session, device_id AS c_device, code AS c_code,
				note AS c_note, author AS c_author, claimed_at AS c_claimed, seen_at AS c_seen, changed_at AS c_changed
			FROM study_claim FINAL
			WHERE {study:String} = '' OR study = {study:String}
		)
		GROUP BY c_id
		ORDER BY claimedUtcUs`, map[string]string{"study": study}, &claims)
	return claims, err
}
