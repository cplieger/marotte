CREATE TABLE forge_connections (
  id         text primary key,
  record     text not null check (json_valid(record)),
  client_key text,
  binding    integer not null,
  credential text
) strict;
CREATE TABLE kiro_api_keys (
  backend text primary key,
  api_key text
) strict;
CREATE TABLE kiro_sign_ins (
  backend    text primary key,
  lapsed     integer not null check (lapsed in (0, 1)),
  credential text
) strict;
CREATE TABLE push_devices (
  id           text primary key,
  subscription text
) strict;
CREATE TABLE push_key (
  one     integer primary key check (one = 1),
  private text
) strict;
CREATE TABLE remembered (
  name  text primary key,
  value text not null
) strict, without rowid;
CREATE TABLE retention_clock (
  one        integer primary key check (one = 1),
  last_look  integer not null,
  wait_until integer not null
) strict;
CREATE TABLE settings_changes(id integer primary key autoincrement, at int not null, who text not null, section text not null, fields text not null) strict;
CREATE TABLE settings_secrets(section text not null, name text not null, binding int not null, text text, at int not null, primary key(section, name)) strict, without rowid;
CREATE TABLE settings_sections(name text primary key, body text not null, tag text not null, was text not null, mark text not null, who text not null, at int not null, offered text) strict, without rowid;
CREATE TABLE settings_unsaved(one int not null primary key check(one = 1), tag text not null) strict;
CREATE TABLE settingsapi_confirmed(
  effect text not null primary key,
  confirmed_at integer not null,
  confirmed_by text not null,
  seen_at integer not null,
  basis text not null
) strict, without rowid;
CREATE TABLE settingsapi_shorter(
  section text not null primary key,
  saved_at integer not null
, again_at integer not null default 0) strict, without rowid;
CREATE TABLE settingsapi_waits(
  effect text not null primary key,
  since integer not null
) strict, without rowid;
CREATE TABLE spec_approvals (
  dir   text not null,
  phase text not null,
  hash  text not null,
  at    integer not null,
  user  text not null,
  primary key (dir, phase)
) strict, without rowid;
CREATE TABLE tool_secrets (
  key   text primary key,
  value text
) strict;
