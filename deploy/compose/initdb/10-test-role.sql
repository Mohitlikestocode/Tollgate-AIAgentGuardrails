-- Dev only. Creates the plain (non-superuser) role the test suite connects as.
-- Superusers skip row-level security, so tests that run as one would prove nothing.
CREATE ROLE tg_test LOGIN PASSWORD 'tg_test_pw' NOSUPERUSER NOBYPASSRLS CREATEDB;
CREATE DATABASE tollgate_test OWNER tg_test;
