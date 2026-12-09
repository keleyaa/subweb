import { createApp } from 'vue';
import App from './App.vue';
import { installActionHints } from './components/actionHints';
import { installRuntimeConfig } from './runtime/config';
installRuntimeConfig(window);
const app = createApp(App);

const root = document.querySelector('#app');
app.mount(root);
app.onUnmount(installActionHints(root));
