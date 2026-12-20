(() => {
  'use strict';
  const section = document.querySelector('[data-mail-test]');
  if (!section) return;
  const form = section.querySelector('[data-mail-test-form]');
  const statusButton = section.querySelector('[data-mail-test-status]');
  const result = section.querySelector('[data-mail-test-result]');
  const endpoint = section.dataset.mailTest;
  let version = 0;
  form.hidden = false; statusButton.hidden = false;
  form.addEventListener('input', () => { version++; result.replaceChildren(); });
  const request = async (method, body) => {
    const response = await fetch(endpoint, {method, headers: {'Accept': 'application/json'}, ...(body ? {body} : {})});
    const data = await response.json();
    return {response, data};
  };
  statusButton.addEventListener('click', async () => {
    statusButton.disabled = true; result.textContent = 'Sprawdzanie stanu…';
    try {
      const {response, data} = await request('GET');
      if (!response.ok) throw new Error();
      const states = {none:'Nie wykonano testu.', queued:'Wiadomość testowa czeka w kolejce.', sent:'Wiadomość testowa została przyjęta do wysyłki. Odpowiedz na nią.', simulated:'Wysyłkę tylko zasymulowano. Test nie jest zaliczony.', failed:'Nie udało się wysłać wiadomości testowej.', replied:'Otrzymano odpowiedź na wiadomość testową.'};
      result.textContent = (states[data.state] || 'Brak danych o stanie testu.') + (data.to ? ' Adres: ' + data.to + '.' : '') + (data.error ? ' ' + data.error : '');
    } catch (_) { result.textContent = 'Nie udało się pobrać stanu testu.'; }
    finally { statusButton.disabled = false; }
  });
  form.addEventListener('submit', async event => {
    event.preventDefault();
    const button = form.querySelector('button'); button.disabled = true; result.textContent = 'Sprawdzanie…';
    try {
      const body = new FormData(form); const currentVersion = version;
      const {response, data} = await request('POST', body);
      if (currentVersion !== version) return;
      if (response.status !== 409 || data.error !== 'confirm_required') { result.textContent = data.message || 'Nie udało się przygotować testu.'; return; }
      result.replaceChildren();
      const text = document.createElement('p'); text.textContent = `Adres: ${data.to}. ${(data.consequences || []).join(' ')}`; result.append(text);
      const confirm = document.createElement('button'); confirm.type = 'button'; confirm.className = 'btn primary'; confirm.textContent = 'Potwierdź wysłanie testu'; result.append(confirm);
      confirm.addEventListener('click', async () => {
        confirm.disabled = true; body.set('confirm', '1');
        try {
          const sent = await request('POST', body);
          result.textContent = sent.response.ok ? 'Test przyjęto do kolejki. Sprawdź jego stan przed uznaniem korespondencji za działającą.' : (sent.data.message || 'Nie udało się rozpocząć testu.');
        } catch (_) { result.textContent = 'Wynik jest nieznany. Sprawdź stan testu przed ponowną próbą.'; }
      });
    } catch (_) { result.textContent = 'Nie udało się przygotować testu. Spróbuj ponownie.'; }
    finally { button.disabled = false; }
  });
})();
