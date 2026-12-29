WITH source AS (
    SELECT items.*,
        concat_ws(' ', file_name, description, original_caption, transcript,
                  ai_description, array_to_string(tags, ' ')) AS body
    FROM items
), ranked AS (
    SELECT source.*,
        to_tsvector('russian', body) AS ru,
        to_tsvector('english', body) AS en,
        plainto_tsquery('russian', $1) AS ru_query,
        plainto_tsquery('english', $1) AS en_query
    FROM source
), matched AS (
    SELECT i.*,
        CASE WHEN $1 = '' THEN 0 ELSE
            ts_rank_cd(ru, ru_query) + ts_rank_cd(en, en_query) +
            CASE WHEN body ~* $4 THEN 1 ELSE 0 END
        END AS relevance
    FROM ranked i
    WHERE ($1 = '' OR body ~* $4
           OR ru @@ ru_query OR en @@ en_query)
      AND /* tag_filter */
)
