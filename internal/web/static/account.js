(() => {
  'use strict';
  const overview = document.querySelector('[data-account-overview]');
  const settings = document.querySelector('[data-account-settings]');
  const heading = document.querySelector('[data-account-heading]');
  const navigation = document.querySelector('[data-account-navigation]');
  if (overview && settings && heading && navigation) {
    const showingSettings = new URLSearchParams(location.search).get('ustawienia') === '1';
    overview.hidden = showingSettings;
    settings.hidden = !showingSettings;
    if (showingSettings) {
      settings.open = true;
      settings.classList.add('account-settings-page');
      settings.querySelector('[data-account-settings-summary]').hidden = true;
      heading.textContent = 'Ustawienia konta';
      navigation.textContent = 'Wróć do konta';
      navigation.href = '/konto?lista=1';
      document.title = 'Ustawienia konta — Domofon';
    }
  }
  const box = document.querySelector('[data-delete-account]');
  if (!box) return;
  box.hidden = false;
  const form = box.querySelector('[data-delete-form]');
  const result = box.querySelector('[data-delete-result]');
  const confirmBox = box.querySelector('[data-delete-confirm]');
  const ack = box.querySelector('[data-delete-ack]');
  const go = box.querySelector('[data-delete-go]');
  const check = box.querySelector('[data-delete-check]');
  let revision = 0;
  const invalidate = () => { revision++; confirmBox.hidden = true; ack.checked = false; go.disabled = true; result.replaceChildren(); };
  form.elements.password.addEventListener('input', invalidate);
  const send = async (confirm, password) => {
    const body = new URLSearchParams({_csrf: form.elements._csrf.value, password});
    if (confirm) body.set('confirm', '1');
    const response = await fetch('/konto/usun', {method: 'POST', headers: {'Accept': 'application/json'}, body});
    return {status: response.status, data: await response.json().catch(() => ({}))};
  };
  form.addEventListener('submit', async event => {
    event.preventDefault(); invalidate();
    const current = revision, password = form.elements.password.value;
    check.disabled = true; result.textContent = 'Sprawdzanie…';
    try {
      const {status, data} = await send(false, password);
      if (current !== revision) return;
      if (status === 409 && data.error === 'confirm_required') {
        result.textContent = (data.consequences || []).join(' ');
        confirmBox.hidden = false;
      } else result.textContent = data.message || 'Nie udało się sprawdzić skutków.';
    } catch (_) { if (current === revision) result.textContent = 'Brak połączenia z serwerem. Spróbuj ponownie.'; }
    finally { check.disabled = false; }
  });
  ack.addEventListener('change', () => { go.disabled = !ack.checked; });
  go.addEventListener('click', async () => {
    go.disabled = true; check.disabled = true; form.elements.password.disabled = true;
    result.textContent = 'Usuwanie konta…';
    try {
      const {status, data} = await send(true, form.elements.password.value);
      if (status === 200 && data.ok) { location.assign('/'); return; }
      result.textContent = data.message || 'Nie udało się usunąć konta.';
      go.disabled = !ack.checked; check.disabled = false; form.elements.password.disabled = false;
    } catch (_) {
      result.textContent = 'Nie udało się potwierdzić wyniku. Sprawdź, czy możesz się zalogować, zanim ponowisz próbę.';
    }
  });
})();
