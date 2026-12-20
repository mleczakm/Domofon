(() => {
  'use strict';
  const box = document.querySelector('[data-delete-account]');
  if (!box) return;
  box.hidden = false; // bez JavaScript sekcja pozostaje ukryta: operacja wymaga dwóch kroków
  const form = box.querySelector('[data-delete-form]');
  const result = box.querySelector('[data-delete-result]');
  const confirmBox = box.querySelector('[data-delete-confirm]');
  const ack = box.querySelector('[data-delete-ack]');
  const go = box.querySelector('[data-delete-go]');
  const send = async confirm => {
    const body = new URLSearchParams({_csrf: form.elements._csrf.value, password: form.elements.password.value});
    if (confirm) body.set('confirm', '1');
    const response = await fetch('/konto/usun', {method: 'POST', headers: {'Accept': 'application/json'}, body});
    return {status: response.status, data: await response.json().catch(() => ({}))};
  };
  form.addEventListener('submit', async event => {
    event.preventDefault();
    confirmBox.hidden = true; ack.checked = false; go.disabled = true;
    result.textContent = 'Sprawdzanie…';
    try {
      const {status, data} = await send(false);
      if (status === 409 && data.error === 'confirm_required') {
        result.textContent = (data.consequences || []).join(' ');
        confirmBox.hidden = false;
      } else {
        result.textContent = data.message || 'Nie udało się sprawdzić skutków.';
      }
    } catch (_) { result.textContent = 'Brak połączenia z serwerem. Spróbuj ponownie.'; }
  });
  ack.addEventListener('change', () => { go.disabled = !ack.checked; });
  go.addEventListener('click', async () => {
    go.disabled = true; result.textContent = 'Usuwanie konta…';
    try {
      const {status, data} = await send(true);
      if (status === 200 && data.ok) { location.assign('/'); return; }
      result.textContent = data.message || 'Nie udało się usunąć konta.'; go.disabled = !ack.checked;
    } catch (_) { result.textContent = 'Brak połączenia z serwerem. Spróbuj ponownie.'; go.disabled = !ack.checked; }
  });
})();
