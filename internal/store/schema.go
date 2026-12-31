package store

import (
	"context"
	"errors"

	"github.com/cplieger/go/sqlitestore"
)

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
// found is the text index of the chats, with a row for each thing a turn can draw, whether it draws it now or not. It
// keeps no text. turns.stale is 0 while the index holds a turn as its lines are (Search, NextStale), at the number of its
// first line, bytes how much text it draws. The rows of a turn in found are numbered from first on: shown of them are drawn
// only while quiet hooks show, then items always, then hidden only while they are hidden. cards.child is the session of a
// sub-agent whose log a card of the turn opens.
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
`}, {SQL: `
create index entries_facts on entries(kind, log, turn) where kind in ('turn_close', 'turn_wake', 'run_named', 'turn_revert');

create table turns (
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
create index turns_stale on turns(id) where stale > 0;
create index turns_first on turns(first);

create table cards (
  turn  integer not null references turns(id),
  child text not null
) strict;
create index cards_turn on cards(turn);

create virtual table found using fts5(text, content='', contentless_delete=1, tokenize='trigram case_sensitive 1');

insert into turns(log, turn)
select distinct log, turn from entries where log in (select id from logs where kind <> 'run' and gone = 0);
`}, {SQL: `
create table memories (
  chat text primary key references chats(id) on delete cascade,
  text text not null,
  back integer not null default 0 check (back in (0, 1))
) strict;
`}, askedStep},
	NoBackup: []string{"asked", "cards", "found", "turns"},
	Restored: func(ctx context.Context, _, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `
insert into turns(log, turn)
select distinct log, turn from entries where log in (select id from logs where kind <> 'run' and gone = 0)`)
		return errors.Join(err, memoriesBack(ctx, nil, tx))
	},
	// The chats of before were asked about long ago, over other settings than those of today.
	WentBack: func(ctx context.Context, before, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `delete from asked`)
		return errors.Join(err, memoriesBack(ctx, before, tx))
	},
}

// memoriesBack has the next start write the saved memories into the files of the Bots.
func memoriesBack(ctx context.Context, _, tx *sqlitestore.Tx) error {
	_, err := tx.ExecContext(ctx, `update memories set back = 1`)
	return err
}

// savePart is what Save writes beside each save in marotte.db.
var savePart = sqlitestore.Part{
	Name: "save",
	Steps: []sqlitestore.Step{{SQL: `
create table last_save (
  one  integer primary key check (one = 1),
  word text not null
) strict;
`}},
}
