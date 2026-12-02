import {createRoot} from 'react-dom/client';
import App from './App.tsx';
import { ToastViewport } from './components/ToastViewport';
import './index.css';

createRoot(document.getElementById('root')!).render(
  <>
    <App />
    <ToastViewport />
  </>
);
