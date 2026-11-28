CREATE TABLE urn_returns (
  urn_id text PRIMARY KEY REFERENCES urns(id) ON DELETE CASCADE,
  returned_at date,
  recipient text NOT NULL DEFAULT '',
  relationship text NOT NULL DEFAULT '',
  notes text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL
);
UPDATE spirits s SET has_urn=false
FROM urns u WHERE u.spirit_id=s.id AND u.status='returned';

CREATE FUNCTION sync_spirit_has_urn() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    UPDATE spirits SET has_urn=false WHERE id=OLD.spirit_id AND has_urn;
    RETURN OLD;
  END IF;
  IF TG_OP = 'UPDATE' AND OLD.spirit_id <> NEW.spirit_id THEN
    UPDATE spirits SET has_urn=false WHERE id=OLD.spirit_id AND has_urn;
  END IF;
  UPDATE spirits SET has_urn=(NEW.status <> 'returned')
  WHERE id=NEW.spirit_id AND has_urn IS DISTINCT FROM (NEW.status <> 'returned');
  RETURN NEW;
END;
$$;

CREATE TRIGGER urns_sync_spirit_has_urn
AFTER INSERT OR UPDATE OF status, spirit_id OR DELETE ON urns
FOR EACH ROW EXECUTE FUNCTION sync_spirit_has_urn();
