// Imports a name only React's development build exports: a production bundle binds it to undefined.
import { act } from 'react';

export const actType = typeof act;
