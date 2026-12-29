SELECT min(t.label)
FROM items i CROSS JOIN LATERAL (
    /* tag_labels */
) t
WHERE t.label IS NOT NULL AND starts_with(normalize(lower(t.label), NFC), $1)
GROUP BY normalize(lower(t.label), NFC)
ORDER BY count(DISTINCT i.id) DESC, normalize(lower(t.label), NFC)
LIMIT 50;
