-- Avoid scanning tag arrays for ordinary searches without a tag filter.
(coalesce(cardinality(/* include */), 0) = 0 AND coalesce(cardinality(/* exclude */), 0) = 0
 OR EXISTS (
    SELECT FROM (
        SELECT ARRAY(
            SELECT normalize(lower(coalesce(label, raw)), NFC)
            FROM ( /* tag_labels */ ) labels
        ) AS keys
    ) indexed
    WHERE indexed.keys @> coalesce(/* include */, '{}'::text[])
      AND NOT (indexed.keys && coalesce(/* exclude */, '{}'::text[]))
 ))
