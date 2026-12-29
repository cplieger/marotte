package store

import "github.com/cplieger/go/sqlitestore"

// chatsPart is the tables of chats.db. A step a released version has gone through is never edited.
//
// chats.head is the chat's record as JSON, which only internal/chat reads into: every chat's head together is small,
// and nothing asks for one of its fields by query.
//
// A log is a chat's own, one of its sub-agents' (session names it, record is its JSON) or a workflow's. gone marks a
// log whose owner was deleted: nobody finds it, and Sweep takes its rows. rewrite counts Replace.
//
// chats.used_at is the last use that updated_at does not tell: a tab that opened or closed, a sign of life of a
// workflow. The deletion by age goes by the later of the two. The tabs that kept the chats so far are not brought over, so
// every chat there counts as used when the column is made.
//
// tabs.chat is the chat that the page of a workflow or a sub-agent belongs to. leases.chat stays
// when the chat is gone, and is ” while nobody knows it. last_save holds a word that every save writes anew (Save).
//
// entries.id is the order of a log and nothing else. line is the entry as JSON, as the page gets it; the columns beside it are the ones
// a query looks for.
var chatsPart = sqlitestore.Part{
	Name: "marotte",
	Steps: []sqlitestore.Step{{SQL: `
create table chats (
  id         text primary key,
  head       text not null check (json_valid(head)),
  updated_at integer not null
) strict;

create table logs (
  id      integer primary key autoincrement,
  kind    text not null check (kind in ('chat', 'child', 'run')),
  owner   text not null,
  session text not null default '',
  record  text check (record is null or json_valid(record)),
  rewrite integer not null default 0,
  gone    integer not null default 0 check (gone in (0, 1))
) strict;
create unique index logs_owner on logs(kind, owner, session) where gone = 0;
create index logs_gone on logs(id) where gone = 1;

create table entries (
  id    integer primary key autoincrement,
  log   integer not null references logs(id),
  turn  text not null,
  seq   integer not null,
  kind  text not null,
  entry text not null,
  line  text not null
) strict;
create index entries_log on entries(log);
create unique index entries_turn on entries(log, turn, seq);
`}, {SQL: `
alter table chats add column used_at integer not null default 0;
update chats set used_at = unixepoch() * 1000;

create table tabs (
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
create index tabs_parent on tabs(parent) where parent is not null;
create index tabs_chat on tabs(chat) where chat is not null;

create table recent (
  chat      text primary key references chats(id) on delete cascade,
  place     integer not null,
  closed_at integer not null,
  pinned    integer not null default 0 check (pinned in (0, 1))
) strict;

create table leases (
  workflow text primary key,
  chat     text not null,
  lease    text not null check (json_valid(lease))
) strict;
create index leases_chat on leases(chat);

create table last_save (
  one  integer primary key check (one = 1),
  word text not null
) strict;
`}},
}
