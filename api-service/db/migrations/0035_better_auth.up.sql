-- CafeMood schema v35 (BRAWUKA-1082 — standalone Better Auth).
--
-- Auth leaves the hosted Supabase project and becomes part of this database.
-- Better Auth owns four tables in `public` with an `auth_` prefix, so the
-- single application pool, one transaction boundary, and the existing
-- `restore.sh` relation checks keep working without a second schema.
--
-- Identity rules:
--   * `auth_user.id` is a UUID. It is the SAME value as `profiles.id`,
--     `checkins.user_id`, `cafes.created_by`, and every other ownership
--     column. The cutover backfill copies the Supabase user id verbatim; it
--     never mints a new one and never merges accounts by email.
--   * `auth_account` keys a provider identity by `(provider_id, account_id)`.
--     `account_id` is the provider's stable subject (`sub`), not the email.
--     That pair is what makes a returning Google user land on the original
--     `profiles.id` after the cutover.
--   * Table and column names are snake_case via Better Auth field mappings.
--   * Every `id` has a database default: Better Auth generates the user id on
--     the password/sign-up path but lets Postgres assign it on the OAuth user,
--     account, and verification inserts.
--
-- No foreign key joins `profiles` to `auth_user`: the app-level teardown owns
-- that ordering explicitly (profile delete, then auth delete) and rollback
-- must be able to keep a profile while its auth row is restored. The auth
-- tables keep their own cascades.
create table if not exists auth_user (
  id             uuid primary key default gen_random_uuid(),
  name           text not null,
  email          text not null,
  email_verified boolean not null default false,
  image          text,
  created_at     timestamptz not null default now(),
  updated_at     timestamptz not null default now(),
  constraint auth_user_email_lowercase check (email = lower(email)),
  constraint auth_user_email_shape check (
    email ~ '^[^@[:space:]]+@[^@[:space:]]+\.[^@[:space:]]+$'
  )
);

create unique index if not exists auth_user_email_key on auth_user (email);

create table if not exists auth_session (
  id         uuid primary key default gen_random_uuid(),
  expires_at timestamptz not null,
  token      text not null,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  ip_address text,
  user_agent text,
  user_id    uuid not null references auth_user (id) on delete cascade
);

create unique index if not exists auth_session_token_key on auth_session (token);
create index if not exists idx_auth_session_user_id on auth_session (user_id);

create table if not exists auth_account (
  id                       uuid primary key default gen_random_uuid(),
  account_id               text not null,
  provider_id              text not null,
  user_id                  uuid not null references auth_user (id) on delete cascade,
  access_token             text,
  refresh_token            text,
  id_token                 text,
  access_token_expires_at  timestamptz,
  refresh_token_expires_at timestamptz,
  scope                    text,
  password                 text,
  created_at               timestamptz not null default now(),
  updated_at               timestamptz not null default now()
);

create unique index if not exists auth_account_provider_account_key
  on auth_account (provider_id, account_id);
create index if not exists idx_auth_account_user_id on auth_account (user_id);

create table if not exists auth_verification (
  id         uuid primary key default gen_random_uuid(),
  identifier text not null,
  value      text not null,
  expires_at timestamptz not null,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now()
);

create index if not exists idx_auth_verification_identifier
  on auth_verification (identifier);
