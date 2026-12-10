// A CommonJS dependency, as many packages still ship one: it reaches React through require(), so
// it shares the page's React only when that require() resolves to the React file too.
const React = require('react');

const Theme = React.createContext('no provider');

function useTheme() {
  const [suffix] = React.useState('!');
  return React.useContext(Theme) + suffix;
}

module.exports = { Theme, useTheme };
