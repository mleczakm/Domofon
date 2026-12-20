"""Przygotuj dane kolizji imion wyłącznie w tymczasowej bazie testu przeglądarki."""
import os
import sqlite3
import sys
import tempfile
from pathlib import Path

path = Path(sys.argv[1]).resolve()
temp_root = Path(tempfile.gettempdir()).resolve()
if path.name != 'test.db' or path.parent.parent != temp_root or not path.parent.name.startswith('domofon-ui-'):
    raise SystemExit('Wymagana odizolowana tymczasowa baza testów UI')

with sqlite3.connect(path) as db:
    if sys.argv[2] == 'setup':
        tenant, = db.execute("SELECT id FROM tenants WHERE slug = 'slowackiego2'").fetchone()
        piotr, = db.execute("SELECT id FROM users WHERE email = 'piotr@example.com'").fetchone()
        issue, = db.execute('SELECT id FROM issues WHERE tenant_id = ? AND number = 1', (tenant,)).fetchone()
        db.execute("UPDATE users SET first_name = 'Jan', last_name = 'Kowalski' WHERE id = ?", (piotr,))
        row = db.execute("INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, state, created_at) VALUES (?, ?, 'comment', ?, 'Jan K.', ?, 'done', '2024-01-01T00:00:00Z')",
                         (tenant, issue, piotr, 'Niezależna wzmianka o osobie Jan Kowalski.'))
        print(row.lastrowid)
    elif sys.argv[2] == 'setup_unicode':
        tenant, = db.execute("SELECT id FROM tenants WHERE slug = 'slowackiego2'").fetchone()
        piotr, = db.execute("SELECT id FROM users WHERE email = 'piotr@example.com'").fetchone()
        admin, = db.execute("SELECT id FROM users WHERE email = 'admin@example.com'").fetchone()
        issue, = db.execute('SELECT id FROM issues WHERE tenant_id = ? AND number = 1', (tenant,)).fetchone()
        db.execute("UPDATE users SET first_name = 'Łukasz', last_name = 'Żak' WHERE id = ?", (piotr,))
        db.execute("UPDATE users SET first_name = 'łukasz', last_name = 'żak' WHERE id = ?", (admin,))
        row = db.execute("INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, state, created_at) VALUES (?, ?, 'comment', ?, 'Łukasz Ż.', ?, 'done', '2024-01-01T00:00:00Z')",
                         (tenant, issue, admin, 'Niezależna wzmianka o osobie Łukasz Żak.'))
        print(row.lastrowid)
    elif sys.argv[2] == 'read':
        row = db.execute('SELECT body FROM entries WHERE id = ?', (int(sys.argv[3]),)).fetchone()
        if row is None:
            raise SystemExit('Brak wpisu testowego')
        print(row[0])
    else:
        raise SystemExit('Nieznany tryb')
