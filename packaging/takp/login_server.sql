-- What the local login server needs of a new TAKP database, and does not find.
-- Every statement can run again without harm.

-- The three kinds of server in the client's list.
INSERT IGNORE INTO tblServerListType (ServerListTypeID,ServerListTypeDescription) VALUES (1,'Legends'),(2,'Preferred'),(3,'Standard');

-- The login server makes the first account itself (auto_create_accounts), but
-- does not name its forum account, which had no default.
ALTER TABLE tblLoginServerAccounts ALTER COLUMN ForumName SET DEFAULT '';
