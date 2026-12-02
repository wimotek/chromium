import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import App from './App';
import { ToastViewport } from './components/ToastViewport';
import { installSameOriginApiAuthFetch } from './lib/authFetch';
import './index.css';

installSameOriginApiAuthFetch();

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
    <ToastViewport />
  </StrictMode>
);
