/// <reference types="vite/client" />

declare module '*.vue' {
  import type { DefineComponent } from 'vue';
  const component: DefineComponent<Record<string, unknown>, Record<string, unknown>, unknown>;
  export default component;
}

interface TurnstileRenderOptions {
  sitekey: string;
  action?: string;
  theme?: 'dark' | 'light' | 'auto';
  retry?: 'auto' | 'never';
  callback?: (token: string) => void;
  'error-callback'?: () => void;
  'expired-callback'?: () => void;
}

interface TurnstileApi {
  render: (container: HTMLElement, options: TurnstileRenderOptions) => string | undefined;
  remove?: (widgetId: string) => void;
  reset?: (widgetId?: string) => void;
}

interface Window {
  __SUBWEB_CONFIG__?: unknown;
  config?: unknown;
  turnstile?: TurnstileApi;
}
