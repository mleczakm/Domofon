# Testy interfejsu

Wymagane: Go, Node.js i Chromium. `npm ci --prefix tests/ui`, następnie `npm test --prefix tests/ui`. Opcjonalnie `CHROMIUM_PATH` wskazuje przeglądarkę. Port 127.0.0.1:18472 musi być wolny. Test buduje aplikację, uruchamia ją z nową tymczasową bazą dev-seed, bez SMTP i usług zewnętrznych, a po teście usuwa bazę. Nie używa danych produkcyjnych.
