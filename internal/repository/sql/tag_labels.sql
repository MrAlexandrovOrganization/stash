-- Common label projection for the gallery picker and exact tag filters.
-- A NULL label denotes a legacy value: keep it searchable as stored.
SELECT raw, CASE WHEN raw !~ '[[:cntrl:]]' AND position(',' IN raw) = 0
                      AND position('�' IN raw) = 0 AND left(clean, 1) <> '#'
                      AND char_length(clean) BETWEEN 1 AND 48
                 THEN clean END AS label
FROM unnest(i.tags) AS legacy(raw)
CROSS JOIN LATERAL (
    SELECT normalize(btrim(regexp_replace(btrim(regexp_replace(raw, '[[:space:]]+', ' ', 'g')), '^#', '')), NFC) AS clean
) normalized
