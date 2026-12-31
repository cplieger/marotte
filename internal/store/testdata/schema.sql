CREATE VIRTUAL TABLE found using fts5(text, content='', contentless_delete=1, tokenize='trigram case_sensitive 1');
CREATE TABLE asked (
  one integer primary key check (one = 1)
) strict;
CREATE TABLE cards (
  turn  integer not null references turns(id),
  child text not null
) strict;
CREATE TABLE chats (
  id         text primary key,
  head       text not null check (json_valid(head)),
  updated_at integer not null
, used_at integer not null default 0) strict;
CREATE TABLE entries (
  id    integer primary key autoincrement,
  log   integer not null references logs(id),
  turn  text not null,
  seq   integer not null,
  kind  text not null,
  entry text not null,
  line  text not null
) strict;
CREATE TABLE last_save (
  one  integer primary key check (one = 1),
  word text not null
) strict;
CREATE TABLE leases (
  workflow text primary key,
  chat     text not null,
  lease    text not null check (json_valid(lease))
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
CREATE TABLE memories (
  chat text primary key references chats(id) on delete cascade,
  text text not null,
  back integer not null default 0 check (back in (0, 1))
) strict;
CREATE TABLE recent (
  chat      text primary key references chats(id) on delete cascade,
  place     integer not null,
  closed_at integer not null,
  pinned    integer not null default 0 check (pinned in (0, 1))
) strict;
CREATE TABLE tabs (
  id     text primary key,
  place  integer not null,
  kind   text not null,
  ref    text not null,
  parent text references tabs(id) on delete cascade deferrable initially deferred,
  chat   text,
  seen   integer not null default 0,
  pinned integer not null default 0 check (pinned in (0, 1)),
  owns   integer not null default 0 check (owns in (0, 1)),
  bot    integer not null default 0 check (bot in (0, 1)),
  unique (kind, ref)
) strict;
CREATE TABLE turns (
  id     integer primary key autoincrement,
  log    integer not null references logs(id),
  turn   text not null,
  stale  integer not null default 1,
  at     integer not null default 0,
  bytes  integer not null default 0,
  first  integer not null default 0,
  shown  integer not null default 0,
  items  integer not null default 0,
  hidden integer not null default 0,
  unique (log, turn)
) strict;
CREATE INDEX cards_turn on cards(turn);
CREATE INDEX entries_facts on entries(kind, log, turn) where kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert');
CREATE INDEX entries_log on entries(log);
CREATE UNIQUE INDEX entries_turn on entries(log, turn, seq);
CREATE INDEX leases_chat on leases(chat);
CREATE INDEX logs_gone on logs(id) where gone = 1;
CREATE UNIQUE INDEX logs_owner on logs(kind, owner, session) where gone = 0;
CREATE INDEX tabs_chat on tabs(chat) where chat is not null;
CREATE INDEX tabs_parent on tabs(parent) where parent is not null;
CREATE INDEX turns_first on turns(first);
CREATE INDEX turns_stale on turns(id) where stale > 0;
