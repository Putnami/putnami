// A browser entry that uses one helper of the barrel, as a client bundle of @putnami/web does.
import { escapeHtml } from '../../src/index.browser';

export const escaped = escapeHtml('<a>');
