package appdb

// sourceURLKeys selects (image_id, key) for the url and each original line
// of rows, which has image_id, url and original. Newlines become U+E000
// before json_quote, which leaves it alone, so the split never meets an escape.
func sourceURLKeys(rows string) string {
	return `SELECT image_id, CASE
			WHEN u LIKE 'https://www.%' THEN substr(u, 13)
			WHEN u LIKE 'http://www.%' THEN substr(u, 12)
			WHEN u LIKE 'https://%' THEN substr(u, 9)
			ELSE substr(u, 8) END AS key
		FROM (SELECT s.image_id, trim(j.value, ' ' || char(9, 13)) AS u FROM ` + rows + ` s,
			json_each('[' || replace(json_quote(replace(s.url || char(10) || s.original, char(10), char(57344))), char(57344), '","') || ']') j)
		WHERE (u LIKE 'http://%' OR u LIKE 'https://%') AND key != ''
		GROUP BY image_id, key COLLATE NOCASE`
}
