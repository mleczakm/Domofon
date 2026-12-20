"""Insert a synthetic ambiguous e-mail only into the isolated browser test database."""
import sqlite3
import sys
import tempfile
from pathlib import Path

path = Path(sys.argv[1]).resolve()
if path.name != 'test.db' or path.parent.parent != Path(tempfile.gettempdir()).resolve() or not path.parent.name.startswith('domofon-ui-'):
    raise SystemExit('Wymagana odizolowana tymczasowa baza testów UI')
with sqlite3.connect(path) as db:
    first, = db.execute("SELECT id FROM tenants WHERE slug='slowackiego2'").fetchone()
    second = db.execute("INSERT INTO tenants (slug,name,created_at) VALUES ('inna-testowa','Inna testowa','2024-01-01T00:00:00Z')").lastrowid
    db.execute("INSERT INTO inbound_mail (message_id,from_addr,subject,body,raw,status,note,received_at,candidates) VALUES ('ui-ambiguous@test','zarzadca@example.com','Niejednoznaczny test','Treść niejednoznaczna.',X'00','unmatched','Do sprawdzenia','2024-01-01T00:00:00Z',?)", (f'{first},{second}',))
