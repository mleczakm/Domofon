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
    db.execute('INSERT INTO issues (tenant_id, number, author_id, title, category, visibility, status, created_at, last_activity_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)',
               (tenant, start + 251, user, 'Jedna historyczna sprawa testowa', 'inne', 'all', 'waiting', '2020-02-01T12:00:00Z', '2020-02-01T12:00:00Z'))
    system = db.execute("INSERT INTO users (email, first_name, last_name, password_hash, created_at) VALUES ('ui-manager@example.invalid', 'Zarządca', '', '!', '2024-01-01T00:00:00Z')").lastrowid
    db.execute('INSERT INTO manager_issue_authors (tenant_id, user_id) VALUES (?, ?)', (tenant, system))
    manager_issue = db.execute("INSERT INTO issues (tenant_id, number, author_id, title, category, visibility, status, created_at, last_activity_at, source) VALUES (?, ?, ?, ?, 'inne', 'all', 'answered', ?, ?, 'manager')", (tenant, start + 252, system, 'Wiadomość testowa od zarządcy', '2024-01-01T00:00:00Z', '2024-01-01T00:00:00Z')).lastrowid
    db.execute("INSERT INTO entries (tenant_id, issue_id, kind, author_label, body, state, created_at) VALUES (?, ?, 'manager_reply', 'Zarządca', 'Treść informacji zarządcy dla mieszkańców.', 'done', '2024-01-01T00:00:00Z')", (tenant, manager_issue))
    db.executemany('INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, state, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)',
                   [(tenant, issue_id, 'comment', user, 'Jan K.', f'Długi wpis testowy {i:03d}: ' + 'tekst' * 50, 'done', '2024-01-01T00:00:00Z') for i in range(120)])
    for state, delivery, failure, text in [
        ('sent', 'smtp', '', 'Wiadomość testowa SMTP'),
        ('sent', 'unknown', '', 'Wiadomość testowa bez danych'),
        ('sent', 'simulated', '', 'Wiadomość testowa symulowana'),
        ('failed', '', 'delivery_unknown', 'Wiadomość testowa niepewna'),
        ('failed', '', 'recipient_missing', 'Wiadomość testowa bez adresata'),
    ]:
        db.execute("INSERT INTO entries (tenant_id,issue_id,kind,author_id,author_label,body,state,delivery,failure_code,created_at) VALUES (?,?,'to_manager',?,'Jan K.',?,?,?,?,?)", (tenant, issue_id, user, text, state, delivery, failure, '2024-01-01T00:00:00Z'))
    for mid, subject, body, restricted in [('<ui-unmatched@test>','Test nieprzypisany','Testowa treść odpowiedzi zarządcy.',0),('<ui-restricted@test>','Ukryty temat','Ukryta treść',1)]:
        db.execute("INSERT INTO inbound_mail (message_id,from_addr,subject,body,raw,tenant_id,status,note,received_at,restricted) VALUES (?,'zarzadca@example.com',?,?,?,?,'unmatched','Testowa weryfikacja','2024-01-01T00:00:00Z',?)", (mid, subject, body, b'From: zarzadca@example.com\r\n\r\nTest', tenant, restricted))
    db.execute("INSERT INTO outbox (tenant_id,to_addr,from_name,subject,body,message_id,status,next_attempt_at,created_at,kind) VALUES (?,'jan@example.com','Domofon','TAJNY TEMAT HISTORYCZNY','Test','<ui-old-notice@test>','sent','2024-01-01T00:00:00Z','2024-01-01T00:00:00Z','notice')", (tenant,))
    private_issue, = db.execute('SELECT id FROM issues WHERE tenant_id = ? AND number = 3', (tenant,)).fetchone()
    db.execute("INSERT INTO entries (tenant_id,issue_id,kind,author_id,author_label,body,state,delivery,failure_code,created_at) VALUES (?,?,'to_manager',?,'Jan K.',?,'failed','','delivery_unknown',?)", (tenant, private_issue, user, 'PRYWATNA SYNTETYCZNA NIEPEWNA', '2024-01-01T00:00:00Z'))
    admin, = db.execute("SELECT id FROM users WHERE email = 'admin@example.com'").fetchone()
    db.execute("INSERT INTO notifications (tenant_id,user_id,issue_id,kind,text,created_at) VALUES (?,?,?,'scheduled',?,'2024-01-01T00:00:00Z')", (tenant, admin, private_issue, 'HISTORYCZNE PRYWATNE POWIADOMIENIE #3'))
