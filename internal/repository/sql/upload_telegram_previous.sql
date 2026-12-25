SELECT item_id, storage_path, sha256, sent_at, media_group_id, caption
FROM telegram_receipts WHERE origin=$1 AND chat_id=$2 AND message_id=$3;
