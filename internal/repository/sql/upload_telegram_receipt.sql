INSERT INTO telegram_receipts(origin,chat_id,message_id,sent_at,recovered_at,
    media_group_id,caption,file_unique_id,sha256,item_id,storage_path,created_item)
VALUES ($1,$2,$3,$4,CASE WHEN $1='desktop_export' THEN NOW() END,$5,$6,$7,$8,$9,$10,$11);
