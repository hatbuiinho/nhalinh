ALTER TABLE memorial_tablets
  ALTER COLUMN code SET DEFAULT ('BV' || lpad(nextval('memorial_tablet_code_seq')::text, 6, '0'));

UPDATE memorial_tablets SET code = DEFAULT WHERE code = '';
