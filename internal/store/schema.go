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
`}},
}
