CREATE TABLE chats (
  id         text primary key,
  head       text not null check (json_valid(head)),
  updated_at integer not null
) strict;
CREATE TABLE entries (
  id    integer primary key autoincrement,
  log   integer not null references logs(id),
  turn  text not null,
  seq   integer not null,
  kind  text not null,
  entry text not null,
  line  text not null
) strict;
CREATE TABLE logs (
  id      integer primary key autoincrement,
  kind    text not null check (kind in ('chat', 'child', 'run')),
  owner   text not null,
  session text not null default '',
  record  text check (record is null or json_valid(record)),
  rewrite integer not null default 0,
  gone    integer not null default 0 check (gone in (0, 1))
) strict;
CREATE INDEX entries_log on entries(log);
CREATE UNIQUE INDEX entries_turn on entries(log, turn, seq);
CREATE INDEX logs_gone on logs(id) where gone = 1;
CREATE UNIQUE INDEX logs_owner on logs(kind, owner, session) where gone = 0;
