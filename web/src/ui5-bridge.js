// Compatibility bridge between Datastar's DOM morph and UI5 Web Components.
//
// UI5 reflects default property values and internal host markers onto host attributes.
// During a Datastar fat-morph, attributes omitted from server HTML are removed via
// removeAttribute(), which otherwise sets UI5 string/enum properties to null (crashing
// UI5's shared RenderQueue and freezing checkbox/component re-renders) and strips
// host styling markers. Intercepting removeAttribute() on UI5Element.prototype works
// regardless of esbuild chunk ordering, restores non-Boolean default property values,
// and lets Boolean properties (e.g. checked) clear normally.
import UI5Element from "@ui5/webcomponents-base/dist/UI5Element.js";
import { kebabToCamelCase } from "@ui5/webcomponents-base/dist/util/StringHelper.js";

const ui5DefaultStates = new WeakMap();
function getUI5DefaultState(ctor) {
  let defaults = ui5DefaultStates.get(ctor);
  if (!defaults) {
    try {
      defaults = { ...new ctor()._state };
    } catch {
      defaults = {};
    }
    ui5DefaultStates.set(ctor, defaults);
  }
  return defaults;
}

const UI5_INTERNAL_ATTRS = new Set([
  "desktop",
  "data-sap-ui-fastnavgroup",
  "has-icon",
  "icon-only",
  "breakpoint-size",
  "_aria-level",
  "ui5-table-row-base",
  "ui5-table-cell-base",
]);

const origUI5RemoveAttribute = UI5Element.prototype.removeAttribute;
UI5Element.prototype.removeAttribute = function (name) {
  if (!this._doNotSyncAttributes?.has(name)) {
    const meta = this.constructor.getMetadata?.();
    const pureTag = meta?.getPureTag?.();
    if (name === pureTag || UI5_INTERNAL_ATTRS.has(name)) {
      return;
    }
    const props = meta?.getProperties?.();
    if (props) {
      const propName = kebabToCamelCase(name.replace(/^ui5-/, ""));
      if (Object.prototype.hasOwnProperty.call(props, propName) && props[propName].type !== Boolean) {
        const defVal = getUI5DefaultState(this.constructor)[propName];
        if (defVal !== undefined && defVal !== null) {
          if (this[propName] !== defVal) {
            this[propName] = defVal;
          }
          if (this._rendered) {
            this._updateAttribute(propName, this[propName]);
          }
          return;
        }
      }
    }
  }
  return origUI5RemoveAttribute.call(this, name);
};
