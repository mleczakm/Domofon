# Sekrety wdrożenia: skąd je wziąć

Wszystko ustawia skrypt `scripts/setup-secrets.sh`. Pyta o każdy brakujący sekret, wartości wpisujesz
niewidocznie i trafiają prosto do GitHuba (`gh secret set`), więc nie zostają w historii powłoki.
Można go uruchamiać wiele razy: pomija sekrety, które już są (`--all` pyta o wszystkie).

```bash
scripts/setup-secrets.sh
```

Sekretów radzymin i kiddo nie da się skopiować (GitHub nie pozwala ich odczytać), więc wartości
trzeba wziąć ze źródeł opisanych niżej. Większość jest taka sama jak w radzymin.

## 1. Serwer mikr.us: `MIKRUS_SSH_HOST`, `MIKRUS_SSH_PORT`, `MIKRUS_IPV6`

- Host i port: `wanda192.mikrus.xyz`, `10192` (jak w `infrastructure-mikrus/docs/wanda-operations.md`);
  skrypt podpowiada je jako domyślne.
- IPv6: skrypt odczyta go przez SSH. Ręcznie:

  ```bash
  ssh -p 10192 root@wanda192.mikrus.xyz "ip -6 addr show scope global"
  ```

  Ten sam adres jest w panelu mikr.us przy serwerze.

## 2. Klucz SSH: `SSH_PRIVATE_KEY`

Najlepiej osobny klucz tylko do wdrożeń Domofonu (łatwo go potem odwołać):

```bash
ssh-keygen -t ed25519 -f ~/.ssh/domofon_deploy -N "" -C "domofon deploy"
ssh-copy-id -i ~/.ssh/domofon_deploy.pub -p 10192 root@wanda192.mikrus.xyz
ssh -i ~/.ssh/domofon_deploy -p 10192 root@wanda192.mikrus.xyz true && echo działa
```

Skrypt zapyta o ścieżkę (`~/.ssh/domofon_deploy`) i wyśle plik do GitHuba.

## 3. Cytrus: `CYTRUS_API_TOKEN`

Klucz API mikr.us: <https://mikr.us/panel/?a=api> (ten sam co w radzymin). Wdrożenie samo dodaje
domenę `domofon.mleczki.pl` w Cytrusie na port 8089.

## 4. Cloudflare: `CLOUDFLARE_API_TOKEN`

Token z radzymin nie ma uprawnień do Workerów, więc utwórz nowy:
<https://dash.cloudflare.com/profile/api-tokens> → **Create Token** → **Create Custom Token**.

- Nazwa: `domofon-deploy`
- Uprawnienia:
  - Account → **Workers Scripts** → Edit
  - Account → **Email Routing Addresses** → Read
  - Zone → **Zone** → Read
  - Zone → **DNS** → Edit
  - Zone → **Email Routing Rules** → Edit
  - Zone → **Zone Settings** → Edit (włączenie Email Routing dla subdomeny)
- Account Resources: Include → Twoje konto
- Zone Resources: Include → Specific zone → `mleczki.pl`

Sprawdzenie (wklej token, gdy zapyta):

```bash
read -rsp "Token: " T; echo; curl -s -H "Authorization: Bearer $T" https://api.cloudflare.com/client/v4/user/tokens/verify; unset T
```

## 5. Outsider (wysyłka): `SMTP_PASSWORD` + DKIM

W panelu mikr.us, w usłudze Outsider:

1. Dodaj domenę `domofon.mleczki.pl` i skrzynkę `sprawy@domofon.mleczki.pl`; hasło skrzynki to `SMTP_PASSWORD`.
2. Panel pokaże rekordy DNS. **Rekord DKIM** (selektor i wartość `v=DKIM1; k=rsa; p=…`) to klucz publiczny,
   więc trafia do zmiennych repozytorium (nie sekretów) `OUTSIDER_DKIM_SELECTOR` i `OUTSIDER_DKIM_VALUE`;
   skrypt o nie zapyta, a wdrożenie opublikuje rekord w Cloudflare.
   **Rekordów MX Outsidera nie dodawaj**: pocztę przychodzącą odbiera Cloudflare.
   Jeśli Outsider wymaga rekordu weryfikacyjnego TXT, dodaj go w Cloudflare albo daj znać, dopiszę go do Ansible.
3. Test logowania SMTP (bez wysyłania maila):

   ```bash
   python3 -c "import smtplib,ssl,getpass; s=smtplib.SMTP_SSL('outsider.mikr.us',465,context=ssl.create_default_context()); s.login('sprawy@domofon.mleczki.pl', getpass.getpass('Hasło: ')); print('SMTP OK'); s.quit()"
   ```

## 6. Adres zapasowy: `EMAIL_FALLBACK_ADDRESS`

Tu Worker przekaże list, którego aplikacja nie przyjmie (np. gdy leży). Musi być zweryfikowanym adresem
docelowym Email Routing: Cloudflare → `mleczki.pl` → **Email** → **Email Routing** → **Destination addresses**.
Adres, na który radzymin przekazuje `kontakt@`, jest tam już zweryfikowany.

## 7. Superadmin: `SUPERADMIN_EMAIL` (+ zmienna `SUPERADMIN_NAME`)

Twój adres. Przy pierwszym starcie aplikacja założy konto i wyśle link do ustawienia hasła.

## 8. Generowane: `APP_SECRET`, `EMAIL_WEBHOOK_SECRET`

Skrypt losuje je sam (`openssl rand -hex 32`). Są już ustawione. `APP_SECRET` nie zmieniaj po starcie.

## 9. Opcjonalnie: `TURNSTILE_SITE_KEY`, `TURNSTILE_SECRET_KEY`

Cloudflare → **Turnstile** → **Add widget** → hostname `domofon.mleczki.pl`, tryb Managed. Bez nich
rejestracja działa bez CAPTCHA (z limitem prób z jednego adresu).

## 10. Włączenie wdrożeń

Na końcu skrypt sprawdzi, czy są wszystkie wymagane sekrety, i zaproponuje `DEPLOY_PRODUCTION=true`.
Od tej chwili każdy zielony push na `main` się wdraża. Pierwsze wdrożenie od razu, na ostatnim tagu:

```bash
gh workflow run deploy.yml --repo mleczakm/Domofon --ref "$(gh release view --repo mleczakm/Domofon --json tagName --jq .tagName)"
```

Przebieg: `gh run watch --repo mleczakm/Domofon`. Po udanym wdrożeniu sprawdź skrzynkę z
`SUPERADMIN_EMAIL` (link do hasła) i <https://domofon.mleczki.pl/healthz>.
