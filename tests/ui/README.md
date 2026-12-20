# Testy interfejsu

Wymagane: Go, Node.js, Python 3 (standardowy moduł sqlite3) i Chromium. `npm ci --prefix tests/ui`, następnie `npm test --prefix tests/ui`. Opcjonalnie `CHROMIUM_PATH` wskazuje przeglądarkę. Port 127.0.0.1:18472 musi być wolny. Test buduje aplikację, uruchamia ją z nową tymczasową bazą dev-seed, bez SMTP i usług zewnętrznych, a po teście usuwa bazę. Nie używa danych produkcyjnych. Zestaw tworzy również 250 syntetycznych spraw i 120 wpisów w tymczasowej bazie oraz restartuje serwer, by sprawdzić ponowne połączenie SSE.

`prototyp-integracji.html` jest samodzielną makietą U25 na danych testowych, bez dostawcy i bez połączenia sieciowego. Przycisk sprawdza duplikat i konflikt mapowania w pamięci karty; nie jest implementacją synchronizacji backendu.

Testy przechwytują żądania formularza kontaktowego, generują i odczytują lokalny kod QR zaproszenia, sprawdzają wydruk oraz pracę na telefonie. Scenariusze ogłoszeń używają wyłącznie powiadomień w aplikacji; test poczty działa w trybie symulacji. Testy U14 i U02 dotyczące progów oraz prywatności kolejki i podglądu skutków są zwykłymi testami, bez TODO.

Test B14 z `waiting-order-fixture.py` sprawdza kolejność potwierdzeń SMTP; `reminder-old-fixture.py` przygotowuje historyczną wysyłkę do testu podglądu i potwierdzenia. Skrypty odmawiają pracy poza tymczasową bazą testu.

Dodatkowy test B23 sprawdza kolizję nazw różniących się wielkością polskich liter i ochronę cudzego wpisu. Test używa wyłącznie tymczasowej bazy i syntetycznych kont. Zestaw obejmuje też usunięcie konta, kolejkę niejednoznacznych wiadomości i symulator integracji; nie jest kompletnym audytem dostępności ani sprawdzeniem rzeczywistej poczty lub push.
