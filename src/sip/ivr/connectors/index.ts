import { ConnectorRunner } from './connector-runner';
import { emailConnector } from './email.connector';
import type { ConnectorHandler, ConnectorLoader } from './connector.types';

export const builtinConnectors: ConnectorHandler[] = [emailConnector];

export function createConnectors(load: ConnectorLoader, extra: ConnectorHandler[] = []): ConnectorRunner {
  return new ConnectorRunner(load, [...builtinConnectors, ...extra]);
}

export { ConnectorRunner };
export type { ConnectorHandler, ConnectorLoader, Connectors } from './connector.types';
