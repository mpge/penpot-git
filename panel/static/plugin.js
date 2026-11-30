penpot.ui.open('{{name}}', `?theme=${penpot.theme}`, { width: 360, height: 560 });

penpot.on('themechange', (theme) => {
    penpot.ui.sendMessage({ type: 'theme', theme });
});
