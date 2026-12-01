-- Dev only. Creates the plain (non-superuser) role the test suite connects as.
-- Superusers skip row-level security, so tests that run as one would prove nothing.
CREATE ROLE tg_test LOGIN PASSWORD 'tg_test_pw' NOSUPERUSER NOBYPASSRLS CREATEDB;
CREATE DATABASE tollgate_test OWNER tg_test;

-- The relay's narrow role (see migration 0003 and ADR 0011) and a login that belongs to it.
-- The app role tg_test is deliberately NOT a member: policy-api refuses to start if it is.
CREATE ROLE tg_relay NOLOGIN NOSUPERUSER NOBYPASSRLS;
CREATE ROLE tg_relay_test LOGIN PASSWORD 'tg_relay_test_pw' NOSUPERUSER NOBYPASSRLS IN ROLE tg_relay;
