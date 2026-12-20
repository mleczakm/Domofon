"""Dane wyłącznie do testu na tymczasowej bazie dev-seed."""
import sqlite3
import sys

with sqlite3.connect(sys.argv[1]) as db:
    db.execute('PRAGMA foreign_keys = ON')
    tenant, = db.execute("SELECT id FROM tenants WHERE slug = 'slowackiego2'").fetchone()
    user, = db.execute("SELECT id FROM users WHERE email = 'jan@example.com'").fetchone()
    start, = db.execute('SELECT COALESCE(MAX(number), 0) FROM issues WHERE tenant_id = ?', (tenant,)).fetchone()
    issue_id, = db.execute('SELECT id FROM issues WHERE tenant_id = ? AND number = 1', (tenant,)).fetchone()
    for i in range(250):
        title = 'Najstarsza unikalna sprawa testowa' if i == 0 else f'Syntetyczna sprawa {i:03d}'
        stamp = f'2024-01-{i // 24 + 1:02d}T{i % 24:02d}:00:00Z'
        db.execute('INSERT INTO issues (tenant_id, number, author_id, title, category, visibility, status, created_at, last_activity_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)',
                   (tenant, start + i + 1, user, title, 'inne', 'all', 'waiting', stamp, stamp))
    db.executemany('INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, state, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)',
                   [(tenant, issue_id, 'comment', user, 'Jan K.', f'Długi wpis testowy {i:03d}: ' + 'tekst' * 50, 'done', '2024-01-01T00:00:00Z') for i in range(120)])
