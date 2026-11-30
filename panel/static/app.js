'use strict';

// The password stays in memory and is gone when the panel closes.
let password = '';
let timer = 0;

const $ = (id) => document.getElementById(id);
const dates = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });

function setTheme(theme) {
    document.documentElement.dataset.theme = theme === 'light' ? 'light' : 'dark';
}

setTheme(new URLSearchParams(location.search).get('theme'));
window.addEventListener('message', (event) => {
    if (event.source === window.parent && event.data && event.data.type === 'theme') {
        setTheme(event.data.theme);
    }
});

async function api(path, body) {
    const response = await fetch(path, {
        method: body ? 'POST' : 'GET',
        headers: { Authorization: `Bearer ${password}`, 'Content-Type': 'application/json' },
        body: body ? JSON.stringify(body) : undefined,
    });
    const data = await response.json().catch(() => ({}));
    if (!response.ok) {
        const error = new Error(data.error || 'The service did not answer.');
        error.status = response.status;
        throw error;
    }
    return data;
}

function showError(error) {
    $('error').textContent = error ? error.message : '';
}

function lock() {
    password = '';
    clearTimeout(timer);
    $('panel').hidden = true;
    $('sign-in').hidden = false;
    $('password').focus();
}

function size(bytes) {
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    let unit = 0;
    while (bytes >= 1000 && unit < units.length - 1) {
        bytes /= 1000;
        unit += 1;
    }
    return `${bytes.toFixed(unit && bytes < 10 ? 1 : 0)} ${units[unit]}`;
}

function element(tag, text, className) {
    const node = document.createElement(tag);
    node.textContent = text;
    if (className) {
        node.className = className;
    }
    return node;
}

function render(status) {
    $('sign-in').hidden = true;
    $('panel').hidden = false;
    $('message').hidden = !status.message;
    $('message-label').hidden = !status.message;
    $('action').textContent = status.running ? 'Running' : status.action;
    $('action').disabled = status.running;
    $('history-name').textContent = status.historyName;

    const state = $('state');
    state.replaceChildren();
    if (status.last) {
        const label = status.last.ok ? 'Last run worked' : 'Last run failed';
        state.append(element('strong', label, status.last.ok ? 'ok' : 'bad'));
        state.append(element('p', status.last.summary));
        state.append(element('p', dates.format(new Date(status.last.time)), 'quiet'));
    } else {
        state.append(element('p', status.running ? 'Running.' : 'No runs since the service started.'));
    }
    if (status.started) {
        state.append(element('p', `Started: ${dates.format(new Date(status.started))}`, 'quiet'));
    }
    if (status.next) {
        state.append(element('p', `Next run: ${dates.format(new Date(status.next))}`, 'quiet'));
    }

    $('empty').hidden = status.items.length > 0;
    $('items').replaceChildren(
        ...status.items.map((item) => {
            const row = document.createElement('li');
            const text = document.createElement('div');
            const detail = [dates.format(new Date(item.time)), item.size ? size(item.size) : '', item.detail];
            text.append(element('span', item.title, 'title'));
            text.append(element('span', detail.filter(Boolean).join(', '), 'quiet'));
            row.append(text);
            if (item.download) {
                const button = element('button', 'Download', 'secondary');
                button.type = 'button';
                button.setAttribute('aria-label', `Download ${item.title}`);
                button.addEventListener('click', () => download(item.id));
                row.append(button);
            }
            return row;
        }),
    );
}

async function refresh() {
    clearTimeout(timer);
    try {
        const status = await api('/api/status');
        render(status);
        showError(null);
        timer = setTimeout(refresh, status.running ? 2000 : 30000);
    } catch (error) {
        showError(error);
        if (error.status === 401 || error.status === 429) {
            lock();
        } else {
            timer = setTimeout(refresh, 10000);
        }
    }
}

async function download(id) {
    // Opened now, because browsers block windows that open after a wait.
    const tab = window.open('', '_blank');
    try {
        const { path } = await api('/api/links', { id });
        if (!tab) {
            throw new Error('Allow pop-ups for this panel to download.');
        }
        tab.opener = null;
        tab.location = new URL(path, location.origin).href;
        showError(null);
    } catch (error) {
        if (tab) {
            tab.close();
        }
        showError(error);
    }
}

$('sign-in').addEventListener('submit', (event) => {
    event.preventDefault();
    password = $('password').value;
    $('password').value = '';
    refresh();
});

$('run').addEventListener('submit', async (event) => {
    event.preventDefault();
    $('action').disabled = true;
    try {
        await api('/api/run', { message: $('message').value });
        $('message').value = '';
        await refresh();
    } catch (error) {
        $('action').disabled = false;
        showError(error);
        if (error.status === 401) {
            lock();
        }
    }
});
