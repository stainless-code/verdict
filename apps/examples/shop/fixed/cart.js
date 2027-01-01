export function total(items, coupon) {
  let sum = 0;
  for (const item of items) {
    sum += item.price * item.quantity;
  }
  return sum - (coupon?.amount ?? 0);
}
