-- The table that hands out conversation ids. Apps without it must run this,
-- with message sending paused, before they use this package.

CREATE TABLE IF NOT EXISTS user_message_thread (
  message_id      int(10) unsigned NOT NULL AUTO_INCREMENT,
  identifier      varchar(60) NOT NULL,
  created_at      bigint(20) unsigned NOT NULL,
  last_message_at bigint(20) unsigned NOT NULL,
  PRIMARY KEY (message_id),
  UNIQUE KEY udx_identifier (identifier),
  KEY idx_last_message_at (last_message_at)
) ENGINE=InnoDB;

-- Must return 0 rows, otherwise the backfill fails on udx_identifier:
--   SELECT identifier, COUNT(DISTINCT message_id) AS conversations
--   FROM user_message GROUP BY identifier HAVING conversations > 1;

INSERT INTO user_message_thread (message_id, identifier, created_at, last_message_at)
SELECT m.message_id, MIN(m.identifier), MIN(m.created_at), MAX(m.created_at)
FROM user_message m
LEFT JOIN user_message_thread t ON t.message_id = m.message_id
WHERE t.message_id IS NULL
GROUP BY m.message_id;
