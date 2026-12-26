"""Prices for boxes in the online shop."""

UNIT_PRICE = 0.55


def order_price(quantity):
    """The price of an order in EUR.

    10% off from 500 boxes, and 20% off from 2,000 boxes.
    """
    price = quantity * UNIT_PRICE
    if quantity > 2000:
        price *= 0.80
    elif quantity > 500:
        price *= 0.90
    return round(price, 2)
