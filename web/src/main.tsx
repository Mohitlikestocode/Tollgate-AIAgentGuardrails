import React from 'react';
import { createRoot } from 'react-dom/client';
import { BrowserRouter, MemoryRouter } from 'react-router-dom';

const Router = import.meta.env.VITE_ROUTER === 'hash' ? MemoryRouter : BrowserRouter;
import App from './App';
import './styles/tokens.css';
import './styles/base.css';
import './styles/marketing.css';
import './styles/app.css';

createRoot(document.getElementById('root')!).render(<React.StrictMode><Router><App /></Router></React.StrictMode>);
