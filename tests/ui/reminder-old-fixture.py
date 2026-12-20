"""Prepare confirmed historical delivery exclusively in the temporary UI database."""
import sqlite3
import sys
import tempfile
from datetime import datetime, timedelta, timezone
from pathlib import Path

path = Path(sys.argv[1]).resolve()
if path.name != 'test.db' or path.parent.parent != Path(tempfile.gettempdir()).resolve() or not path.parent.name.startswith('domofon-ui-'):
    raise SystemExit('Wymagana odizolowana tymczasowa baza testów UI')
with sqlite3.connect(path) as db:
    issue, = db.execute("SELECT id FROM issues WHERE tenant_id=(SELECT id FROM tenants WHERE slug='slowackiego2') AND number=?", (int(sys.argv[2]),)).fetchone()
    if sys.argv[3] == 'prepare':
        sent = (datetime.now(timezone.utc) - timedelta(days=100)).replace(microsecond=0).isoformat().replace('+00:00', 'Z')
        db.execute("UPDATE entries SET sent_at=? WHERE issue_id=? AND kind='to_manager' AND delivery='smtp'", (sent, issue))
        db.execute("UPDATE tenants SET escalation_email='eskalacja@example.com' WHERE slug='slowackiego2'")
    print(db.execute("SELECT COUNT(*) FROM entries WHERE issue_id=? AND kind='to_manager'", (issue,)).fetchone()[0])
