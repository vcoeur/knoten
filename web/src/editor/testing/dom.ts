/** What CodeMirror asks of a page and jsdom does not have. There is no layout, so everything is at 0. */
const nowhere = { left: 0, right: 0, top: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0 };

Range.prototype.getClientRects = () => [] as unknown as DOMRectList;
Range.prototype.getBoundingClientRect = () => nowhere as DOMRect;
Element.prototype.scrollIntoView = () => {};
