"""Dwie syntetyczne wysyłki do sprawdzenia kolejności potwierdzeń SMTP."""
import sqlite3
import sys
import tempfile
from datetime import datetime, timedelta, timezone
from pathlib import Path

path = Path(sys.argv[1]).resolve()
temp_root = Path(tempfile.gettempdir()).resolve()
if path.name != 'test.db' or path.parent.parent != temp_root or not path.parent.name.startswith('domofon-ui-'):
    raise SystemExit('Wymagana odizolowana tymczasowa baza testów UI')

with sqlite3.connect(path) as db:
    tenant, = db.execute("SELECT id FROM tenants WHERE slug = 'slowackiego2'").fetchone()
    user, = db.execute("SELECT id FROM users WHERE email = 'jan@example.com'").fetchone()
    issue, = db.execute('SELECT id FROM issues WHERE tenant_id = ? AND number = ? AND visibility = ?', (tenant, int(sys.argv[2]), 'all')).fetchone()
    recent = (datetime.now(timezone.utc) - timedelta(minutes=1)).replace(microsecond=0)
    old = recent - timedelta(days=365)
    stamp = lambda value: value.isoformat().replace('+00:00', 'Z')
    for sent_at, body, created in [(recent, 'Pierwsza wiadomość potwierdzona później', '2022-01-01T00:00:00Z'), (old, 'Druga wiadomość potwierdzona wcześniej', '2022-01-02T00:00:00Z')]:
        db.execute("INSERT INTO entries (tenant_id,issue_id,kind,author_id,author_label,body,state,delivery,sent_at,created_at) VALUES (?,?,'to_manager',?,'Jan K.',?,'sent','smtp',?,?)", (tenant, issue, user, body, stamp(sent_at), created))
    print(stamp(recent))
