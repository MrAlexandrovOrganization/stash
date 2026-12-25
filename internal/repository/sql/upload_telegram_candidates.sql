SELECT %s FROM items WHERE size = $1 OR (file_unique_id = NULLIF($2,'') AND NOT file_unique_id_legacy_duplicate)
ORDER BY (file_unique_id = $2) DESC NULLS LAST, file_unique_id_legacy_duplicate, id
