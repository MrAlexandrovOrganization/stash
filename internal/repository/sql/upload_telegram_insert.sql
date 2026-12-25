INSERT INTO items(id,type,file_name,content_type,size,storage_path,description,tags,
    source,original_caption,file_unique_id,created_at,updated_at,sent_at,telegram_file_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,NULLIF($15,''))
RETURNING %s
