-- 0015_problem_code_sequence.sql
-- Ticket 01: Auto-assign sequential Problem Code (P1000, P1001, ...) starting at 1000.

CREATE SEQUENCE IF NOT EXISTS problem_code_seq START WITH 1000 INCREMENT BY 1;
