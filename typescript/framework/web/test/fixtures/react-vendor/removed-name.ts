// Imports a name no build of React 19 exports, as a package written for React 18 can.
// @ts-expect-error findDOMNode left react-dom in React 19.
import { findDOMNode } from 'react-dom';

export const findDOMNodeType = typeof findDOMNode;
