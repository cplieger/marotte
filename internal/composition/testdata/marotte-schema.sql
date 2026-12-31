CREATE TABLE forge_connections (
  id         text primary key,
  record     text not null check (json_valid(record)),
  client_key text,
  binding    integer not null,
  credential text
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
CREATE TABLE retention_clock (
  one        integer primary key check (one = 1),
  last_look  integer not null,
  wait_until integer not null
) strict;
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
