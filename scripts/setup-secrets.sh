#!/usr/bin/env bash
# Sets the GitHub secrets and variables of the production deploy, one by one.
# Values are typed hidden (or read from a file) and piped straight to `gh`, so they
# never land in the shell history, in arguments or on screen. See docs/sekrety.md.
#
#   scripts/setup-secrets.sh            # ask for every missing secret
#   scripts/setup-secrets.sh --all      # ask for every secret, also the ones already set
set -euo pipefail

REPO="${REPO:-mleczakm/Domofon}"
SSH_HOST_DEFAULT="wanda192.mikrus.xyz"
SSH_PORT_DEFAULT="10192"
ASK_ALL=false
[[ "${1:-}" == "--all" ]] && ASK_ALL=true

command -v gh >/dev/null || { echo "Potrzebne jest gh (GitHub CLI)." >&2; exit 1; }
gh auth status >/dev/null 2>&1 || { echo "Zaloguj się: gh auth login" >&2; exit 1; }

existing="$(gh secret list --repo "$REPO" --json name --jq '.[].name')"
has() { grep -qx "$1" <<<"$existing"; }

# want NAME DESCRIPTION -> 0 when the secret should be asked for
want() {
	local name=$1 desc=$2
	echo
	echo "== $name"
	echo "   $desc"
	if has "$name" && ! $ASK_ALL; then
		echo "   Już ustawiony, pomijam (uruchom z --all, żeby zmienić)."
		return 1
	fi
	return 0
}

# set_hidden NAME DESCRIPTION [optional]
set_hidden() {
	local name=$1 desc=$2 optional=${3:-}
	want "$name" "$desc" || return 0
	local value
	read -rsp "   Wartość${optional:+ (Enter = pomiń)}: " value
	echo
	if [[ -z "$value" ]]; then
		[[ -n "$optional" ]] && { echo "   Pominięty."; return 0; }
		echo "   Pusta wartość, pomijam. Wróć do tego później." >&2
		return 0
	fi
	printf '%s' "$value" | gh secret set "$name" --repo "$REPO"
	unset value
}

# set_plain NAME DESCRIPTION DEFAULT (not secret, shown while typing); the value is kept in $PLAIN
PLAIN=""
set_plain() {
	local name=$1 desc=$2 def=$3
	PLAIN=$def
	want "$name" "$desc" || return 0
	local value
	read -rp "   Wartość [$def]: " value
	value=${value:-$def}
	PLAIN=$value
	if [[ -z "$value" ]]; then
		echo "   Pusta wartość, pomijam. Wróć do tego później." >&2
		return 0
	fi
	printf '%s' "$value" | gh secret set "$name" --repo "$REPO"
}

# set_random NAME DESCRIPTION
set_random() {
	local name=$1 desc=$2
	want "$name" "$desc" || return 0
	openssl rand -hex 32 | gh secret set "$name" --repo "$REPO"
	echo "   Wygenerowany losowo."
}

echo "Sekrety repozytorium $REPO"

set_plain MIKRUS_SSH_HOST "Host SSH serwera mikr.us (ten sam co w radzymin)." "$SSH_HOST_DEFAULT"
ssh_host=$PLAIN
set_plain MIKRUS_SSH_PORT "Port SSH serwera mikr.us." "$SSH_PORT_DEFAULT"
ssh_port=$PLAIN

if want SSH_PRIVATE_KEY "Klucz prywatny, którym CI loguje się na serwer jako root (plik, np. ~/.ssh/domofon_deploy)."; then
	read -rp "   Ścieżka do klucza prywatnego: " key
	key=${key/#\~/$HOME}
	if [[ -f "$key" ]]; then
		gh secret set SSH_PRIVATE_KEY --repo "$REPO" <"$key"
	else
		echo "   Nie ma pliku $key, pomijam." >&2
	fi
fi

if want MIKRUS_IPV6 "Publiczny adres IPv6 serwera (na nim nasłuchuje kontener, Cytrus kieruje tam ruch)."; then
	guess=""
	read -rp "   Odczytać przez SSH z $ssh_host:$ssh_port? [T/n] " yn
	if [[ "${yn:-T}" =~ ^[TtYy]$ ]]; then
		guess=$(ssh -p "$ssh_port" "root@$ssh_host" \
			"ip -6 addr show scope global | awk '/inet6/{print \$2}' | cut -d/ -f1 | head -1" 2>/dev/null || true)
		[[ -n "$guess" ]] && echo "   Znaleziony: $guess"
	fi
	read -rp "   Adres IPv6 [${guess}]: " ipv6
	ipv6=${ipv6:-$guess}
	if [[ -n "$ipv6" ]]; then
		printf '%s' "$ipv6" | gh secret set MIKRUS_IPV6 --repo "$REPO"
	else
		echo "   Pusty adres, pomijam." >&2
	fi
fi

set_hidden CYTRUS_API_TOKEN "Klucz API mikr.us: https://mikr.us/panel/?a=api"
set_hidden CLOUDFLARE_API_TOKEN "Token Cloudflare z uprawnieniami z docs/sekrety.md (DNS, Email Routing, Workers)."
set_hidden SMTP_PASSWORD "Hasło skrzynki sprawy@domofon.mleczki.pl w Outsiderze (mikr.us)."
set_plain EMAIL_FALLBACK_ADDRESS "Zweryfikowany adres docelowy Email Routing na listy, których aplikacja nie przyjmie." ""
set_plain SUPERADMIN_EMAIL "Twój adres: konto superadmina, dostaniesz na niego link do ustawienia hasła." ""
set_random APP_SECRET "Losowy klucz aplikacji (podpisuje identyfikatory wątków; nie zmieniaj po starcie)."
set_random EMAIL_WEBHOOK_SECRET "Wspólny klucz aplikacji i Workera (Ansible ustawia go w obu)."
set_hidden TURNSTILE_SITE_KEY "Cloudflare Turnstile, klucz witryny (opcjonalnie)." optional
set_hidden TURNSTILE_SECRET_KEY "Cloudflare Turnstile, klucz tajny (opcjonalnie)." optional

echo
echo "== Zmienne repozytorium"
current_name=$(gh variable get SUPERADMIN_NAME --repo "$REPO" 2>/dev/null || true)
read -rp "   SUPERADMIN_NAME (imię i nazwisko superadmina) [${current_name:-pomiń}]: " name
[[ -n "$name" ]] && gh variable set SUPERADMIN_NAME --repo "$REPO" --body "$name"

echo
echo "== DKIM Outsidera (klucz publiczny, więc zmienne repozytorium, nie sekrety)"
echo "   Panel Outsidera pokazuje rekord TXT, np. outsider._domainkey.domofon.mleczki.pl = \"v=DKIM1; k=rsa; p=...\"."
current_sel=$(gh variable get OUTSIDER_DKIM_SELECTOR --repo "$REPO" 2>/dev/null || true)
read -rp "   Selektor (część przed ._domainkey) [${current_sel:-pomiń}]: " sel
if [[ -n "$sel" ]]; then
	sel=${sel%%._domainkey*}
	read -rp "   Wartość rekordu (v=DKIM1; ...): " dkim
	if [[ "$dkim" == v=DKIM1* ]]; then
		gh variable set OUTSIDER_DKIM_SELECTOR --repo "$REPO" --body "$sel"
		gh variable set OUTSIDER_DKIM_VALUE --repo "$REPO" --body "$dkim"
	else
		echo "   Wartość powinna zaczynać się od v=DKIM1, pomijam." >&2
	fi
fi

missing=()
existing="$(gh secret list --repo "$REPO" --json name --jq '.[].name')"
for n in MIKRUS_SSH_HOST MIKRUS_SSH_PORT SSH_PRIVATE_KEY MIKRUS_IPV6 CYTRUS_API_TOKEN CLOUDFLARE_API_TOKEN \
	SMTP_PASSWORD EMAIL_FALLBACK_ADDRESS SUPERADMIN_EMAIL APP_SECRET EMAIL_WEBHOOK_SECRET; do
	has "$n" || missing+=("$n")
done
echo
if ((${#missing[@]})); then
	echo "Brakuje jeszcze: ${missing[*]}. Uruchom skrypt ponownie, gdy je zdobędziesz."
	exit 0
fi
deploy=$(gh variable get DEPLOY_PRODUCTION --repo "$REPO" 2>/dev/null || true)
if [[ "$deploy" != "true" ]]; then
	read -rp "Wszystkie wymagane sekrety są. Włączyć wdrożenia (DEPLOY_PRODUCTION=true)? [t/N] " yn
	if [[ "${yn:-N}" =~ ^[TtYy]$ ]]; then
		gh variable set DEPLOY_PRODUCTION --repo "$REPO" --body true
		echo "Włączone. Pierwsze wdrożenie: gh workflow run deploy.yml --repo $REPO --ref \$(gh release view --repo $REPO --json tagName --jq .tagName)"
	fi
else
	echo "Wdrożenia są włączone."
fi
